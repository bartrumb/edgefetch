package hubstore

import (
	"os"
	"path/filepath"
)

// maxVersionsInMemory bounds the versions a hub without a data directory keeps.
const maxVersionsInMemory = 64

// SwapLastVersion keeps a page for the next comparison and returns the version that was kept before, or nil. What is
// private to a user is compared with that user's versions only.
func (s *Store) SwapLastVersion(ownerID string, private bool, pageURL, markdown string) (previous *string) {
	scope := publicSetScope
	if private {
		scope = "private-" + sha256Hex([]byte(ownerID))[:40]
	}
	name := sha256Hex([]byte(pageURL))
	s.versionsMu.Lock()
	defer s.versionsMu.Unlock()
	if s.dataDir == "" {
		key := scope + "/" + name
		before, found := s.versions[key]
		if found {
			previous = &before
		} else if len(s.versions) >= maxVersionsInMemory {
			for old := range s.versions {
				delete(s.versions, old)
				break
			}
		}
		if s.versions == nil {
			s.versions = map[string]string{}
		}
		s.versions[key] = markdown
		return previous
	}
	path := filepath.Join(s.dataDir, "versions", scope, name[:2], name+".md")
	if raw, err := os.ReadFile(path); err == nil {
		before := string(raw)
		previous = &before
	}
	if previous == nil || *previous != markdown {
		_ = atomicWriteFile(path, []byte(markdown)) // the next comparison then finds an older version, or none
	}
	return previous
}
