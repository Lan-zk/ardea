package api

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/Lan-zk/ardea/internal/configimport"
)

// Export destinations and the plugin store need not exist yet. Resolve the
// longest existing prefix, rejecting broken links instead of following them later.
func resolvedPath(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	suffix := ""
	for {
		_, err = os.Lstat(path)
		if !os.IsNotExist(err) {
			if err != nil {
				return "", err
			}
			base, err := filepath.EvalSymlinks(path)
			if err != nil {
				return "", err
			}
			return filepath.Join(base, suffix), nil
		}
		parent := filepath.Dir(path)
		if path == parent {
			return "", err
		}
		suffix = filepath.Join(filepath.Base(path), suffix)
		path = parent
	}
}

func (s *Server) externalPath(path string) (string, error) {
	denied := invalid("path unavailable for import or export")
	mgr := s.svc.PluginManager()
	if mgr == nil {
		return "", denied
	}
	target, err := resolvedPath(path)
	if err != nil {
		return "", denied
	}
	for _, dir := range []string{filepath.Dir(mgr.ConfigPath), mgr.StoreDir} {
		protected, err := resolvedPath(dir)
		if err != nil {
			return "", denied
		}
		// Case-insensitive filesystems must also reject differently cased aliases.
		rel, err := filepath.Rel(strings.ToLower(protected), strings.ToLower(target))
		if err == nil && filepath.IsLocal(rel) {
			return "", denied
		}
	}
	return target, nil
}

func (s *Server) externalMagpie(dir string) (*configimport.MagpieSnapshot, error) {
	if strings.TrimSpace(dir) == "" {
		var err error
		dir, err = configimport.DefaultMagpieDir()
		if err != nil {
			return nil, err
		}
	}
	path, err := s.externalPath(dir)
	if err != nil {
		return nil, err
	}
	return configimport.DiscoverMagpie(path)
}
