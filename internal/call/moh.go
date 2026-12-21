package call

import (
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	diaudio "github.com/emiago/diago/audio"
	"github.com/sappsys/VoIP_Server/internal/config"
)

// MOHTracks returns the hold music to play: the playlist of dir if it has one
// (config.MOHPlaylistFile), else its .wav files sorted alphanumerically by filename.
// A playlist whose files are all gone counts as none, so that callers hear music.
// If dir is empty, falls back to moh.wav in the parent directory (legacy layout).
func MOHTracks(dir string) ([]string, error) {
	tracks, err := wavFilesIn(dir)
	if err != nil {
		return nil, err
	}
	if playlist, _, err := MOHPlaylist(dir); err != nil {
		return nil, err
	} else if len(playlist) > 0 {
		for i, name := range playlist {
			playlist[i] = filepath.Join(dir, name)
		}
		return playlist, nil
	}
	if len(tracks) > 0 {
		return tracks, nil
	}
	parent := filepath.Dir(dir)
	for _, name := range []string{"moh.wav", "hold.wav"} {
		p := filepath.Join(parent, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return []string{p}, nil
		}
	}
	return nil, fmt.Errorf("no moh wav files in %s", dir)
}

func wavFilesIn(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.EqualFold(filepath.Ext(e.Name()), ".wav") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	tracks := make([]string, len(names))
	for i, n := range names {
		tracks[i] = filepath.Join(dir, n)
	}
	return tracks, nil
}

// MOHPlaylist returns the names in the playlist of dir whose files exist, in playing
// order, and whether to play in random order instead; no names if there is no playlist.
func MOHPlaylist(dir string) (names []string, random bool, err error) {
	data, err := os.ReadFile(filepath.Join(dir, config.MOHPlaylistFile))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	files, err := wavFilesIn(dir)
	if err != nil {
		return nil, false, err
	}
	for _, name := range strings.Split(string(data), "\n") {
		name = strings.TrimSuffix(name, "\r")
		if name == config.MOHRandomLine {
			random = true
			continue
		}
		if slices.Contains(files, filepath.Join(dir, name)) && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names, random, nil
}

// trackOrder returns a function giving the track to play next, without end: in the
// order given, or shuffled anew for every round and never the same one twice running.
func trackOrder(tracks []string, random bool) func() string {
	round := slices.Clone(tracks)
	next, last := 0, ""
	return func() string {
		if next == len(round) {
			next = 0
		}
		if next == 0 && random {
			rand.Shuffle(len(round), func(i, j int) { round[i], round[j] = round[j], round[i] })
			if len(round) > 1 && round[0] == last {
				i := 1 + rand.IntN(len(round)-1)
				round[0], round[i] = round[i], round[0]
			}
		}
		next++
		last = round[next-1]
		return last
	}
}

// SaveMOHPlaylist sets the files to play, in this order or in random order. It applies to callers put
// on hold from then on.
func SaveMOHPlaylist(dir string, names []string, random bool) error {
	f, err := os.CreateTemp(dir, ".playlist-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	text := strings.Join(names, "\n") + "\n"
	if random {
		text = config.MOHRandomLine + "\n" + text
	}
	_, err = io.WriteString(f, text)
	if err == nil {
		err = f.Chmod(0o644)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, config.MOHPlaylistFile))
}

// WAVInfo describes a WAV file.
type WAVInfo struct {
	SampleRate, Channels, Bits int
	Duration                   time.Duration
}

// InspectWAV reads the header of a WAV file and reports whether it can be played on
// hold: 16-bit PCM, mono or stereo, 8 to 192 kHz.
func InspectWAV(path string) (info WAVInfo, err error) {
	defer func() { // the file may be anything
		if p := recover(); p != nil {
			err = errors.New("not a valid WAV file")
		}
	}()
	f, err := os.Open(path)
	if err != nil {
		return info, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return info, err
	}
	wr := diaudio.NewWavReader(f)
	if err := wr.ReadHeaders(); err != nil {
		return info, errors.New("not a valid WAV file")
	}
	info = WAVInfo{SampleRate: int(wr.SampleRate), Channels: int(wr.NumChannels), Bits: int(wr.BitsPerSample)}
	switch {
	case wr.WavAudioFormat != 1 && wr.WavAudioFormat != 0xFFFE || info.Bits != 16:
		return info, errors.New("the file must be uncompressed 16-bit PCM")
	case info.Channels != 1 && info.Channels != 2:
		return info, fmt.Errorf("%d channels: the file must be mono or stereo", info.Channels)
	case info.SampleRate < 8000 || info.SampleRate > 192000:
		return info, fmt.Errorf("sample rate %d Hz: it must be 8000 to 192000 Hz", info.SampleRate)
	}
	bytesPerSecond := int64(info.SampleRate * info.Channels * 2)
	size := int64(wr.DataSize)
	switch {
	case size < 2*int64(info.Channels):
		return info, errors.New("the file contains no audio")
	case size > st.Size() || size%2 != 0:
		return info, errors.New("the file is incomplete")
	}
	info.Duration = time.Duration(size) * time.Second / time.Duration(bytesPerSecond)
	return info, nil
}
