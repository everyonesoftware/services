package dashboard

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"services/internal/groups"
)

const maxCachedRegistryImages = 512

type registryTagCache struct {
	mu      sync.RWMutex
	path    string
	entries map[string]groups.RegistryTags
}

// SetRegistryTagCache restores locally saved registry observations before serving.
func (s *Server) SetRegistryTagCache(path string) error {
	s.registryTagCache.path = path
	entries := make(map[string]groups.RegistryTags)
	data, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(data, &entries); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	s.registryTagCache.entries = entries
	return nil
}

func (c *registryTagCache) get(key string) (groups.RegistryTags, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	result, ok := c.entries[key]
	return result, ok
}

func (c *registryTagCache) save(results map[string]groups.RegistryTags) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var entries map[string]groups.RegistryTags
	for key, result := range results {
		if !result.CheckedAt.After(c.entries[key].CheckedAt) {
			continue
		}
		if entries == nil {
			entries = make(map[string]groups.RegistryTags, len(c.entries)+len(results))
			maps.Copy(entries, c.entries)
		}
		entries[key] = result
	}
	if entries == nil {
		return nil
	}
	if len(entries) > maxCachedRegistryImages {
		keys := slices.Collect(maps.Keys(entries))
		slices.SortFunc(keys, func(a, b string) int { return entries[b].CheckedAt.Compare(entries[a].CheckedAt) })
		for _, key := range keys[maxCachedRegistryImages:] {
			delete(entries, key)
		}
	}
	if c.path != "" {
		if err := writeRegistryTagCache(c.path, entries); err != nil {
			return err
		}
	}
	c.entries = entries
	return nil
}

func writeRegistryTagCache(path string, entries map[string]groups.RegistryTags) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".registry-tags-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(entries)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
