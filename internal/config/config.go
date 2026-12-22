// Package config stores zen-tunnel's services: one entry per connector token, in a file only the
// user can read (config.json under the user's config directory, or ZEN_TUNNEL_CONFIG).
package config

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Service is one saved connector.
type Service struct {
	Server string `json:"server"`
	Token  string `json:"token"`
	// Name and Target are what the server said at login, shown by `zen-tunnel list`.
	Name   string `json:"name,omitempty"`
	Target string `json:"target,omitempty"`
	Only   string `json:"only,omitempty"`
}

// File is the whole configuration.
type File struct {
	Services []Service `json:"services"`
}

// Path is where the configuration lives.
func Path() (string, error) {
	if p := os.Getenv("ZEN_TUNNEL_CONFIG"); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "zen-tunnel", "config.json"), nil
}

// Load reads the configuration; a missing file is an empty one.
func Load() (File, error) {
	var f File
	path, err := Path()
	if err != nil {
		return f, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	return f, json.Unmarshal(data, &f)
}

// Save writes the configuration atomically with owner-only permissions.
func Save(f File) error {
	path, err := Path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Put adds a service, replacing one with the same token.
func (f *File) Put(s Service) {
	for i := range f.Services {
		if f.Services[i].Token == s.Token {
			f.Services[i] = s
			return
		}
	}
	f.Services = append(f.Services, s)
}

// Remove drops the services named `which`, or whose token starts with it (at least 8
// characters, so "zct_" alone matches nothing); it returns how many.
func (f *File) Remove(which string) int {
	kept := f.Services[:0]
	removed := 0
	for _, s := range f.Services {
		prefix := len(which) >= 8 && len(s.Token) >= len(which) && s.Token[:len(which)] == which
		if s.Name == which || prefix {
			removed++
			continue
		}
		kept = append(kept, s)
	}
	f.Services = kept
	return removed
}
