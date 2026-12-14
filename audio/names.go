package audio

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pridkett/bbs-common/tap"
)

// Names maps the SHA-256 of a sound file to its name.
type Names map[string]string

// maxNamedFiles stops a scan of the wrong directory.
const maxNamedFiles = 10000

// LoadNames hashes the sound files under each directory, so a clip with the
// same bytes is reported by name: the file's path in the directory without
// its extension, such as "move" or "music/rain". It reads .ogg and .opus
// files, and headerless PCM as .s16le, .pcm or .raw. The first directory
// wins when two files are the same.
func LoadNames(dirs ...string) (Names, error) {
	names := Names{}
	for _, dir := range dirs {
		if st, err := os.Stat(dir); err != nil {
			return nil, fmt.Errorf("audio names: %w", err)
		} else if !st.IsDir() {
			return nil, fmt.Errorf("audio names: %s is a file; name the directory that holds the sound files", dir)
		}
		found := 0
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			ext := filepath.Ext(path)
			switch strings.ToLower(ext) {
			case ".ogg", ".opus", ".s16le", ".pcm", ".raw":
			default:
				return nil
			}
			if found++; found > maxNamedFiles {
				return fmt.Errorf("more than %d sound files; name a smaller directory", maxNamedFiles)
			}
			if info, err := d.Info(); err != nil || info.Size() > tap.MaxMusicBytes {
				return err // too large to be uploaded
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			key := hex.EncodeToString(sum[:])
			if _, dup := names[key]; !dup {
				names[key] = filepath.ToSlash(strings.TrimSuffix(rel, ext))
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("audio names: %s: %w", dir, err)
		}
		if found == 0 {
			return nil, fmt.Errorf("audio names: no .ogg, .opus, .s16le, .pcm or .raw files in %s", dir)
		}
	}
	return names, nil
}

// CheckPattern explains a pattern that could never match.
func (n Names) CheckPattern(pattern string) error {
	if bus, ok := strings.CutPrefix(pattern, "bus:"); ok {
		if bus != Effects && bus != Music {
			return fmt.Errorf("unknown bus %q (use bus:%s or bus:%s)", bus, Effects, Music)
		}
		return nil
	}
	if pattern == "any" || hashPattern.MatchString(strings.TrimPrefix(pattern, "sha:")) {
		return nil
	}
	if len(n) == 0 {
		return fmt.Errorf("cannot look for the sound %q: no sound files are loaded, so sounds are known only by hash; give the directory of sound files (--audio-names, or audio_names on start), or use any, bus:effects, bus:music or sha:HASH", pattern)
	}
	var known []string
	for _, name := range n {
		if matches(name, "", pattern) {
			return nil
		}
		known = append(known, name)
	}
	slices.Sort(known)
	known = slices.Compact(known)
	more := ""
	if len(known) > 40 {
		more = fmt.Sprintf(" and %d more", len(known)-40)
		known = known[:40]
	}
	return fmt.Errorf("no sound file is named %q; known sounds: %s%s", pattern, strings.Join(known, ", "), more)
}
