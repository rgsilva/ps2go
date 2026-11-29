#!/bin/sh
# Adds the audio PCSX2 recorded (ps2test.py --capture PREFIX -> PREFIX.wav) to a
# video made another way, for example ffmpeg's x11grab of the harness display.
#
#   mux-audio.sh VIDEO.mp4 AUDIO.wav OFFSET OUT.mp4
#
# OFFSET is how many seconds after the video's first frame the audio starts
# (negative: the audio started first). Measure it from wall clock times:
# date +%s.%N right before ffmpeg starts the x11grab (and run it with
# -use_wallclock_as_timestamps 1), and the "audio start (wall clock T)" line
# the harness prints; OFFSET = T - video start. The video is copied, the
# audio is AAC. The emulator and x11grab only stay in step while PCSX2 runs at
# full speed: check that the harness's start and stop lines are as far apart as
# the audio is long. When a run is slower than real time, use the capture's
# own video (PREFIX.mkv: video and sound from the emulator, in sync) instead.
set -e
[ $# -eq 4 ] || { sed -n '2,17p' "$0" | sed 's/^# \{0,1\}//'; exit 2; }
video=$1 audio=$2 offset=$3 out=$4
if [ "${offset#-}" != "$offset" ]; then
	# Audio first: cut its head instead of delaying the video.
	exec ffmpeg -loglevel error -y -i "$video" -ss "${offset#-}" -i "$audio" -map 0:v -map 1:a -c:v copy -c:a aac -b:a 128k -shortest "$out"
fi
exec ffmpeg -loglevel error -y -i "$video" -itsoffset "$offset" -i "$audio" -map 0:v -map 1:a -c:v copy -c:a aac -b:a 128k -shortest "$out"
