// Package recording writes the audio of a call to a WAV file.
package recording

import (
	"bufio"
	"encoding/binary"
	"errors"
	"os"
	"sync"
	"time"
)

const (
	rate = 8000
	// mixDelay is how long audio waits for the other party's before it is written.
	mixDelay = rate
	// A phone that is silent may send nothing. Audio that arrives later than
	// maxBehind after the last leaves the gap in the recording; audio that runs
	// further than maxAhead ahead of the clock (a backlog) is dropped.
	maxBehind = rate / 5
	maxAhead  = rate / 2

	headerSize = 44
)

var errClosed = errors.New("recording is closed")

// Writer mixes the parties of a call into one 8 kHz mono WAV file. Audio is placed
// by the time it arrives, so silence and hold keep their length.
type Writer struct {
	mu     sync.Mutex
	f      *os.File
	buf    *bufio.Writer
	path   string
	start  time.Time
	now    func() time.Time
	base   int64 // position of mix[0]
	mix    []int32
	next   [2]int64 // where each party's next sample goes
	closed bool
	err    error
}

// Create starts a recording. It gets its name when it is closed; until then the
// file is called path.part.
func Create(path string) (*Writer, error) {
	f, err := os.OpenFile(path+".part", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	w := &Writer{f: f, buf: bufio.NewWriter(f), path: path, now: time.Now}
	w.start = w.now()
	_, w.err = w.buf.Write(make([]byte, headerSize))
	return w, w.err
}

// Restart begins the recording now instead of when it was created. It must not be
// called once audio was added.
func (w *Writer) Restart() {
	w.mu.Lock()
	w.start = w.now()
	w.mu.Unlock()
}

// Add records audio that one party (0 or 1) has just said.
func (w *Writer) Add(party int, pcm []int16) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.err != nil || len(pcm) == 0 {
		return
	}
	now := int64(w.now().Sub(w.start).Seconds() * rate)
	at := w.next[party]
	switch clock := now - int64(len(pcm)); {
	case at < clock-maxBehind:
		at = clock
	case at > clock+maxAhead:
		return
	}
	at = max(at, w.base)
	end := at + int64(len(pcm))
	if grow := end - w.base - int64(len(w.mix)); grow > 0 {
		w.mix = append(w.mix, make([]int32, grow)...)
	}
	for i, s := range pcm {
		w.mix[at-w.base+int64(i)] += int32(s)
	}
	w.next[party] = end
	if n := now - mixDelay - w.base; n > mixDelay/4 {
		w.flush(min(n, int64(len(w.mix))))
	}
}

func (w *Writer) flush(n int64) {
	b := make([]byte, 0, 2*n)
	for _, v := range w.mix[:n] {
		b = binary.LittleEndian.AppendUint16(b, uint16(int16(max(-32768, min(32767, v)))))
	}
	if _, err := w.buf.Write(b); err != nil && w.err == nil {
		w.err = err
	}
	w.mix = append(w.mix[:0], w.mix[n:]...)
	w.base += n
}

// Close finishes the file and returns its length.
func (w *Writer) Close() (time.Duration, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, errClosed
	}
	w.closed = true
	w.flush(int64(len(w.mix)))
	err := errors.Join(w.err, w.buf.Flush())
	if _, werr := w.f.WriteAt(header(w.base), 0); err == nil {
		err = werr
	}
	if cerr := w.f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(w.f.Name(), w.path)
	}
	return time.Duration(w.base) * time.Second / rate, err
}

// Discard drops the recording, finished or not.
func (w *Writer) Discard() {
	_, _ = w.Close()
	_ = os.Remove(w.f.Name())
	_ = os.Remove(w.path)
}

func header(samples int64) []byte {
	size := uint32(min(samples*2, 1<<32-1-headerSize))
	b := append(make([]byte, 0, headerSize), "RIFF"...)
	b = binary.LittleEndian.AppendUint32(b, size+headerSize-8)
	b = append(b, "WAVEfmt "...)
	b = binary.LittleEndian.AppendUint32(b, 16)
	b = binary.LittleEndian.AppendUint16(b, 1) // PCM
	b = binary.LittleEndian.AppendUint16(b, 1) // mono
	b = binary.LittleEndian.AppendUint32(b, rate)
	b = binary.LittleEndian.AppendUint32(b, rate*2)
	b = binary.LittleEndian.AppendUint16(b, 2)
	b = binary.LittleEndian.AppendUint16(b, 16)
	b = append(b, "data"...)
	return binary.LittleEndian.AppendUint32(b, size)
}
