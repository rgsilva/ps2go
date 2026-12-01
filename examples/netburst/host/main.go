// Host side of examples/netburst: listens on :17790; per connection it
// reads a mode byte and sends 40000 bytes (byte i = i % 251): mode B in one
// write, T and Q as 1000 writes of 100 bytes 1 ms apart (100000 bytes), the
// others as 400 writes of 100 bytes 3 ms apart.
package main

import (
	"io"
	"log"
	"net"
	"time"
)

func main() {
	ln, err := net.Listen("tcp", ":17790")
	if err != nil {
		log.Fatal(err)
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go serve(c)
	}
}

func serve(c net.Conn) {
	defer c.Close()
	var m [1]byte
	if _, err := io.ReadFull(c, m[:]); err != nil {
		log.Print(err)
		return
	}
	size, gap := 40000, 3*time.Millisecond
	if m[0] == 'T' || m[0] == 'Q' {
		size, gap = 100000, time.Millisecond
		go io.Copy(io.Discard, c)
	}
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i % 251)
	}
	t0 := time.Now()
	if m[0] == 'B' {
		_, err := c.Write(data)
		log.Printf("mode %c: one write, err=%v, %v", m[0], err, time.Since(t0))
	} else {
		var slow time.Duration
		for i := 0; i < len(data); i += 100 {
			t := time.Now()
			if _, err := c.Write(data[i : i+100]); err != nil {
				log.Printf("mode %c: write %d: %v", m[0], i, err)
				return
			}
			slow = max(slow, time.Since(t))
			time.Sleep(gap)
		}
		log.Printf("mode %c: %d writes in %v, slowest %v", m[0], size/100, time.Since(t0), slow)
	}
	c.SetReadDeadline(time.Now().Add(40 * time.Second))
	n, err := io.Copy(io.Discard, c)
	log.Printf("mode %c: peer done after %v (%d bytes, %v)", m[0], time.Since(t0), n, err)
}
