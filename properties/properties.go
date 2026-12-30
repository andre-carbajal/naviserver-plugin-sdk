// Package properties provides comment-preserving parsing and atomic writing of
// key=value configuration files (such as server.properties).
package properties

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type line struct {
	raw   string
	key   string
	value string
	isKV  bool
}

// File represents a parsed key=value properties file with comments and ordering preserved.
type File struct {
	lines []line
}

// ParseFile reads and parses a properties file from disk.
// If the file does not exist, an empty File is returned without error.
func ParseFile(path string) (*File, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &File{}, nil
		}
		return nil, err
	}
	defer f.Close()
	return Parse(f)
}

// Parse parses a properties document from r.
func Parse(r io.Reader) (*File, error) {
	const maxLineBytes = 1024 * 1024
	props := &File{}
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), maxLineBytes)
	for scanner.Scan() {
		rawLine := scanner.Text()
		l := line{raw: rawLine}

		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			props.lines = append(props.lines, l)
			continue
		}

		parts := strings.SplitN(rawLine, "=", 2)
		if len(parts) != 2 {
			props.lines = append(props.lines, l)
			continue
		}

		key := strings.TrimSpace(parts[0])
		if key == "" {
			props.lines = append(props.lines, l)
			continue
		}

		l.key = key
		l.value = strings.TrimSpace(parts[1])
		l.isKV = true
		props.lines = append(props.lines, l)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return props, nil
}

// Get returns the last value for key, matching standard properties precedence.
func (f *File) Get(key string) (string, bool) {
	var foundVal string
	found := false
	for _, l := range f.lines {
		if l.isKV && l.key == key {
			foundVal = l.value
			found = true
		}
	}
	return foundVal, found
}

// GetAll returns all values for key in appearance order.
func (f *File) GetAll(key string) []string {
	var values []string
	for _, l := range f.lines {
		if l.isKV && l.key == key {
			values = append(values, l.value)
		}
	}
	return values
}

// Set updates key in-place or appends it if not present.
func (f *File) Set(key, value string) {
	f.SetMany(map[string]string{key: value})
}

// SetMany updates existing keys in-place and appends missing keys in sorted order.
// Duplicate occurrences of updated keys are consolidated by commenting out subsequent duplicates.
func (f *File) SetMany(updates map[string]string) {
	seen := make(map[string]bool, len(updates))

	for i := range f.lines {
		l := &f.lines[i]
		if !l.isKV {
			continue
		}
		newVal, ok := updates[l.key]
		if !ok {
			continue
		}
		if seen[l.key] {
			l.isKV = false
			l.raw = "# NaviServer consolidated duplicate " + l.key
			continue
		}
		l.value = newVal
		l.raw = fmt.Sprintf("%s=%s", l.key, newVal)
		seen[l.key] = true
	}

	missing := make([]string, 0, len(updates))
	for key := range updates {
		if !seen[key] {
			missing = append(missing, key)
		}
	}
	slices.Sort(missing)
	for _, key := range missing {
		val := updates[key]
		f.lines = append(f.lines, line{
			raw:   fmt.Sprintf("%s=%s", key, val),
			key:   key,
			value: val,
			isKV:  true,
		})
	}
}

// Bytes serializes the properties file with trailing newlines.
func (f *File) Bytes() []byte {
	var buf bytes.Buffer
	for _, l := range f.lines {
		buf.WriteString(l.raw)
		buf.WriteByte('\n')
	}
	return buf.Bytes()
}

// WriteAtomic writes the properties file to disk atomically via a temporary file
// in the destination directory followed by os.Rename.
func (f *File) WriteAtomic(path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("failed to create properties directory: %w", err)
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".properties-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(f.Bytes()); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
