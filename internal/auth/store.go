package auth

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/gofrs/flock"
)

// Credential is what the CLI keeps for one Hatchbox host: either an OAuth access and refresh
// token pair from `hatchbox login`, or a personal API token from `hatchbox login --token`.
type Credential struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	ExpiresAt    time.Time `json:"expires_at,omitzero"`
	Scope        string    `json:"scope,omitempty"`
}

// Personal reports whether this is a personal API token, which never expires or refreshes.
func (c Credential) Personal() bool { return c.RefreshToken == "" }

// Store keeps credentials in one JSON file, keyed by host origin, so a token is only ever
// sent to the host that issued it. Readers and writers that must not interleave (a refresh)
// hold the lock file.
type Store struct {
	path string
	// pendingPath holds sign-ins waiting for their second step, apart from credentials.json
	// so older versions still read that file
	pendingPath string
	lock        *flock.Flock
	// The file lock is per process and re-entrant, so goroutines sharing a Store also
	// take this
	mu sync.Mutex
}

// NewStore keeps credentials in dir/credentials.json.
func NewStore(dir string) *Store {
	return &Store{
		path:        filepath.Join(dir, "credentials.json"),
		pendingPath: filepath.Join(dir, "pending-login.json"),
		lock:        flock.New(filepath.Join(dir, "credentials.lock")),
	}
}

// Locked runs fn while holding the store's lock, across processes.
func (s *Store) Locked(fn func() error) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.lock.Lock(); err != nil {
		return err
	}
	defer s.lock.Unlock()
	return fn()
}

// Get returns the credential for host, if there is one.
func (s *Store) Get(host string) (Credential, bool, error) {
	all, err := readJSON[Credential](s.path)
	if err != nil {
		return Credential{}, false, err
	}
	c, ok := all[host]
	return c, ok, nil
}

// Put saves the credential for host. Call it inside Locked.
func (s *Store) Put(host string, c Credential) error {
	all, err := readJSON[Credential](s.path)
	if err != nil {
		return err
	}
	all[host] = c
	return writeJSON(s.path, all)
}

// Delete forgets the credential for host. Call it inside Locked.
func (s *Store) Delete(host string) error {
	all, err := readJSON[Credential](s.path)
	if err != nil {
		return err
	}
	delete(all, host)
	return writeJSON(s.path, all)
}

// GetPending returns the sign-in waiting for its second step on host, if there is one.
func (s *Store) GetPending(host string) (Pending, bool, error) {
	all, err := readJSON[Pending](s.pendingPath)
	if err != nil {
		return Pending{}, false, err
	}
	p, ok := all[host]
	return p, ok, nil
}

// PutPending saves a sign-in waiting for its second step, replacing any earlier one for host.
// Call it inside Locked.
func (s *Store) PutPending(host string, p Pending) error {
	all, err := readJSON[Pending](s.pendingPath)
	if err != nil {
		return err
	}
	all[host] = p
	return writeJSON(s.pendingPath, all)
}

// DeletePending forgets host's waiting sign-in. Call it inside Locked.
func (s *Store) DeletePending(host string) error {
	all, err := readJSON[Pending](s.pendingPath)
	if err != nil {
		return err
	}
	if _, ok := all[host]; !ok {
		return nil
	}
	delete(all, host)
	return writeJSON(s.pendingPath, all)
}

func readJSON[T any](path string) (map[string]T, error) {
	all := map[string]T{}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return all, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, errors.New("can't read " + path + "; delete it and run hatchbox login")
	}
	return all, nil
}

// write replaces the file in one rename, so a reader never sees half of it.
func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "credentials-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
