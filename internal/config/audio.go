package config

import "path/filepath"

// AudioPaths are the directories for audio made while the PBX runs. They are kept
// next to the database, which has the lists of what is in them.
type AudioPaths struct{ root string }

// AudioPaths returns the audio directories. cfgDir is the directory of config.toml.
func (c *Config) AudioPaths(cfgDir string) AudioPaths {
	db := c.Database.Path
	if !filepath.IsAbs(db) {
		db = filepath.Join(cfgDir, db)
	}
	return AudioPaths{filepath.Dir(db)}
}

func (p AudioPaths) VoicemailRoot() string { return filepath.Join(p.root, "voicemail") }

// Mailbox is where the messages of an extension are.
func (p AudioPaths) Mailbox(ext string) string {
	return filepath.Join(p.VoicemailRoot(), filepath.Base(ext))
}

// Message is the file of a voicemail message.
func (p AudioPaths) Message(ext, file string) string {
	return filepath.Join(p.Mailbox(ext), filepath.Base(file))
}

// Greeting is what callers of a mailbox hear, if the file exists.
func (p AudioPaths) Greeting(ext string) string { return filepath.Join(p.Mailbox(ext), "greeting.wav") }

func (p AudioPaths) MenuRoot() string { return filepath.Join(p.root, "menus") }

// MenuGreeting is what callers of a menu (auto attendant) hear.
func (p AudioPaths) MenuGreeting(number string) string {
	return filepath.Join(p.MenuRoot(), filepath.Base(number)+".wav")
}

func (p AudioPaths) RecordingRoot() string { return filepath.Join(p.root, "recordings") }

// Recording is the file of a recorded call.
func (p AudioPaths) Recording(file string) string {
	return filepath.Join(p.RecordingRoot(), filepath.Base(file))
}
