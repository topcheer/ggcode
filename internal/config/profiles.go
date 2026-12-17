package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ProfilesDir returns the directory holding named config profiles.
func ProfilesDir() string {
	dir := ConfigDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "profiles")
}

// ProfilePath resolves a profile name to its YAML file. Empty and "default"
// resolve to the regular user config path.
func ProfilePath(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "default" {
		return ConfigPath(), nil
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return "", fmt.Errorf("invalid profile name %q", name)
	}
	dir := ProfilesDir()
	if dir == "" {
		return "", fmt.Errorf("cannot resolve config directory")
	}
	return filepath.Join(dir, name+".yaml"), nil
}

// ListProfiles returns the names of profile YAML files, sorted. The implicit
// "default" profile is not included.
func ListProfiles() []string {
	dir := ProfilesDir()
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		if name == "" || name == "default" {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ProfileNameForPath returns the profile name for a config path, or "default"
// when the path is not a named profile.
func ProfileNameForPath(path string) string {
	dir := ProfilesDir()
	if dir == "" || strings.TrimSpace(path) == "" {
		return "default"
	}
	cleanPath := filepath.Clean(path)
	rel, err := filepath.Rel(filepath.Clean(dir), cleanPath)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "default"
	}
	ext := filepath.Ext(rel)
	if ext != ".yaml" && ext != ".yml" {
		return "default"
	}
	name := strings.TrimSuffix(rel, ext)
	if name == "" {
		return "default"
	}
	return name
}
