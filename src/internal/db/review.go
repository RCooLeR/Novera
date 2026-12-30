package db

import (
	"context"
	"errors"
)

// ReviewedConnection contains only the local query target. Profile credentials
// and other connection settings must never enter an approval message.
type ReviewedConnection struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	File string `json:"file"`
}

func readTarget(p Profile) ReviewedConnection {
	return ReviewedConnection{ID: p.ID, Name: p.Name, Kind: p.Kind, File: p.File}
}

// ReviewConnection is a host-only operation. Network profiles remain ineligible.
func ReviewConnection(s *Service, id string) (ReviewedConnection, error) {
	p, err := s.queryProfile(id)
	return readTarget(p), err
}

// Resolve once so an edit made during approval cannot redirect the read
// between the identity check and opening the selected file.
func (target ReviewedConnection) resolve(ctx context.Context, s *Service) (Profile, error) {
	if err := ctx.Err(); err != nil {
		return Profile{}, err
	}
	p, err := s.queryProfile(target.ID)
	if err != nil {
		return Profile{}, err
	}
	if target != readTarget(p) {
		return Profile{}, errors.New("database connection changed after review. Review the new connection before continuing")
	}
	return p, nil
}

// Query runs the ordinary guarded query against the approved profile.
func (target ReviewedConnection) Query(ctx context.Context, s *Service, query string, limit int) (QueryResult, error) {
	p, err := target.resolve(ctx, s)
	if err != nil {
		return QueryResult{}, err
	}
	return s.query(ctx, p, query, limit)
}

// ListTables returns metadata from the approved profile.
func (target ReviewedConnection) ListTables(ctx context.Context, s *Service) ([]Table, error) {
	p, err := target.resolve(ctx, s)
	if err != nil {
		return nil, err
	}
	return s.listTables(ctx, p)
}
