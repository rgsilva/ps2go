// Package audio plays sound on the PlayStation 2 through the ps2sdk's audsrv
// IOP module (on libsd, the open source SPU2 driver).
//
// Two kinds of playback share the SPU2:
//
//   - Effects (Cache): short ADPCM samples kept in SPU RAM and played on
//     hardware voices with volume and pan. 23 voices (core 1 voices 1..23),
//     about 2.0 MB of SPU RAM (2097152 - 0x5010 bytes). Uploads, voice
//     starts and volumes go through audsrv's own sample calls (libsd and
//     audsrv are the only IOP modules); the Cache keeps a copy of audsrv's
//     sample list.
//   - Music: a looping stream. SPU ADPCM from a file (snd.EncodeMusic) is read
//     with fio's asynchronous reads, decoded on the EE into a PCM ring and
//     moved to audsrv's ring buffer by a C thread, so a long frame does not
//     starve the output.
//
// Call Update once per frame. Volumes and pan are float32 in 0..1 and -1..1.
// No Go code runs in an interrupt or in the feeder thread. After an IOP
// reset the next call boots audsrv again: samples are uploaded again when
// played, the music stream restarts from the loop start of its file.
package audio

import "errors"

// Errors.
var (
	ErrNotInit = errors.New("audio: not initialized")
	ErrBoot    = errors.New("audio: audsrv did not start")
	ErrNoSpace = errors.New("audio: no room in SPU RAM")
	ErrFormat  = errors.New("audio: bad sound file")
	ErrRate    = errors.New("audio: sample rate differs from the output rate")
	ErrDMA     = errors.New("audio: the SPU2 DMA did not end")
)

// Config for Init.
type Config struct {
	Rate           int // music output rate: 11025, 22050 (default), 32000, 44100 or 48000
	BufferMS       int // PCM ring fill the music keeps ahead of the output (default 400)
	FeederPriority int // EE priority of the feeder thread; 0 (the default) is above the main thread, which runs at 1
	// Console diagnostics: LibsdPath loads libsd from a path (rom0:LIBSD)
	// instead of the ELF's; NoFeeder starts no feeder thread (no music).
	LibsdPath string
	NoFeeder  bool
}

// Trace, when set, is called before (done false) and after (done true,
// code 0 or negative) each step of Init and of an upload that waits:
// module loads (code: module id), RPC binds, audsrv calls, the SPU2 DMA.
var Trace func(step string, done bool, code int)

func trace(step string, done bool, code int) {
	if Trace != nil {
		Trace(step, done, code)
	}
}

// SPU RAM left for samples.
const (
	spuBase = 0x5010 // audsrv's first sample
	spuEnd  = 2097152
	// SPUCapacity is the number of bytes of samples SPU RAM holds.
	SPUCapacity = spuEnd - spuBase
	// Voices is the number of effect voices.
	Voices     = 23
	firstVoice = 1
)

var (
	inited   bool
	bootGen  = -1
	cfg      Config
	master   = float32(1)
	musicVol = float32(1)
	fxVol    = float32(1)

	// Time of the last Update, and Update's cost.
	nowUS      int64
	updLastUS  int64
	updMaxUS   int64
	updTotalUS int64
	updCount   int64
)

// Init loads the IOP modules and starts audsrv. The IOP must not be reset
// afterwards without the audio package noticing (it does, through
// sifrpc.Generation, on the next call). Load order: after the network
// modules (their load resets the IOP) and after the pad and memory card
// modules is fine; audsrv needs only the ROM's cdvdman.
func Init(c Config) error {
	if c.Rate == 0 {
		c.Rate = 22050
	}
	if c.BufferMS == 0 {
		c.BufferMS = 400
	}
	cfg = c
	if err := sysModules(); err != nil {
		return err
	}
	if err := boot(); err != nil {
		return err
	}
	inited = true
	return nil
}

func boot() error {
	if r := sysBoot(cfg.Rate); r != 0 {
		return errors.New("audio: boot failed: " + itoa(r))
	}
	if r := sysSpuBoot(stageSize); r != 0 {
		return errors.New("audio: sample staging failed: " + itoa(r))
	}
	bootGen = sysGeneration()
	trace("feeder thread start", false, 0)
	err := musicBoot()
	trace("feeder thread start", true, errCode(err))
	if err != nil {
		return err
	}
	cacheReboot()
	applyBVOL(true)
	return nil
}

func errCode(err error) int {
	if err != nil {
		return -1
	}
	return 0
}

// ensure re-boots audsrv after an IOP reset.
func ensure() bool {
	if !inited {
		return false
	}
	if bootGen != sysGeneration() {
		if err := sysModules(); err != nil {
			return false
		}
		if err := boot(); err != nil {
			return false
		}
	}
	return true
}

// Shutdown stops the feeder thread and the music. Call it before a program
// resets the IOP on purpose and does not want audio back.
func Shutdown() {
	if !inited {
		return
	}
	musicClose()
	sysFeedStop()
	inited = false
}

// SetMasterVolume sets the volume of everything (0..1). Effects use it when
// they start; the music at once.
func SetMasterVolume(v float32) { master = clamp01(v); applyBVOL(false) }

// SetMusicVolume sets the music volume (0..1).
func SetMusicVolume(v float32) { musicVol = clamp01(v); applyBVOL(false) }

// SetEffectsVolume sets the volume of effects started from now on (0..1).
func SetEffectsVolume(v float32) { fxVol = clamp01(v) }

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i, neg := len(b), n < 0
	if neg {
		n = -n
	}
	for ; n > 0; n /= 10 {
		i--
		b[i] = byte('0' + n%10)
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// Update does the per-frame work: reads and decodes music, volume ramps. It
// does not allocate.
func Update() {
	if !ensure() {
		return
	}
	t0 := sysNowUS()
	musicUpdate()
	rampBVOL()
	t1 := sysNowUS()
	nowUS = t1
	updLastUS = t1 - t0
	if updLastUS > updMaxUS {
		updMaxUS = updLastUS
	}
	updTotalUS += updLastUS
	updCount++
}

// Stats are counters for an on-screen display or a log.
type Stats struct {
	VoicesBusy      int   // effect voices playing
	SPUUsed         int   // bytes of SPU RAM holding samples (and uploads in progress)
	SPUTop          int   // bytes from the sample base to the end of the highest sample (holes included)
	Evictions       int   // samples evicted for room
	Flushes         int   // times SPU RAM was flushed for room (see Cache)
	Stolen          int   // voices silenced so a flush could take their samples
	Loads           int   // samples uploaded
	Reloads         int   // uploads of a sample that was in SPU RAM before
	Skipped         int   // plays of a sound not in SPU RAM (queued for upload, not played then)
	Late            int   // of those, played when the upload finished
	LoadQueueLost   int   // upload requests dropped (queue full, or no room that could be freed)
	LoadStepMaxUS   int64 // longest single load step (disc read collect, IOP copy, DMA start)
	Dropped         int   // plays dropped (no free voice)
	MusicRing       int   // frames waiting in the PCM ring
	MusicPlaying    bool
	UnderrunFrames  uint32 // frames of silence put in for music that was not ready
	FedFrames       uint32 // frames the feeder thread gave audsrv (music and silence)
	SourceStalls    int    // updates that could not decode for want of file data
	MusicReadErrors int    // music reads that failed (retried; 8 in a row stop the music)
	UpdateLastUS    int64
	UpdateMaxUS     int64
	UpdateAvgUS     int64
	FeederAlive     bool
	MainPrio        int // EE thread priorities, for diagnostics
	FeederPrio      int
}

// GetStats returns the counters.
func GetStats() Stats {
	s := Stats{}
	fillCacheStats(&s)
	fillMusicStats(&s)
	s.MainPrio, s.FeederPrio = sysPrio(false), sysPrio(true)
	s.UpdateLastUS, s.UpdateMaxUS = updLastUS, updMaxUS
	if updCount > 0 {
		s.UpdateAvgUS = updTotalUS / updCount
	}
	return s
}
