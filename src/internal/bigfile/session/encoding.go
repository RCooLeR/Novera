package session

import (
	"errors"
	"os"

	"novera/internal/bigfile/document"
)

type encodingChange struct {
	generation uint64
	name       string
}

var errEncodingEditSession = errors.New("finish editing and clear the staged changes before switching encodings")

// BeginEncodingTransition reserves exactly the requested viewer generation.
// The ownership test and admission barrier share the same registry lock.
func (r *Registry) BeginEncodingTransition(id string, generation uint64, encoding string) (*Transition, error) {
	return r.beginTransition(id, &encodingChange{generation: generation, name: encoding})
}

func (change *encodingChange) validate(e *entry, owners int) error {
	if change.generation == 0 || change.generation != e.generation {
		return errors.New("the file was reloaded. Choose the encoding again")
	}
	if owners != 1 {
		return errors.New("close other views and Data Tools for this file before switching encodings")
	}
	if e.editStatus.Load() != noEdits {
		return errEncodingEditSession
	}
	return e.doc.Metadata().ValidateViewerEncoding(change.name)
}

// During the transition only this owner can replace the document. Keep a
// manual choice on a growing file but never transfer it to a rotated log.
func (t *Transition) openDocument(path string) (*document.FileDocument, error) {
	e := t.entry
	if t.encoding == nil {
		return document.OpenFileForViewer(path, e.doc.Metadata().PersistentViewerEncoding(), e.identity)
	}
	if err := e.doc.ValidateUnchanged(); err != nil {
		return nil, err
	}
	doc, err := document.OpenFileForViewer(path, t.encoding.name, nil)
	if err != nil {
		return nil, err
	}
	identity, err := doc.OpenedFileInfo()
	if err == nil && !os.SameFile(e.identity, identity) {
		err = document.ErrSourceChanged
	}
	if err == nil {
		err = e.doc.ValidateUnchanged()
	}
	if err != nil {
		return nil, errors.Join(err, doc.Close())
	}
	return doc, nil
}
