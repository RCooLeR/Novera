package bigfile

import "novera/internal/bigfile/document"

// ClearIndexCache removes only the managed index files after a renderer
// confirmation. Clearing does not change the preference for future files.
func (s *FileService) ClearIndexCache() (int, error) {
	return document.ClearIndexCache()
}
