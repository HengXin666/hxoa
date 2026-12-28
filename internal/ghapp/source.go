package ghapp

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"sync"
	"time"
)

// Fresh is how long a token must still live when a command gets it: an exec
// runs at most 30 minutes, so every command finishes with a valid token
const Fresh = 35 * time.Minute

// retryAfter keeps a failing App from costing every exec a round trip
const retryAfter = time.Minute

// Source watches the config file and keeps one installation token in memory
type Source struct {
	Path   string
	Client *Client

	mu      sync.Mutex
	stamp   [2]int64 // config file mtime and size the cache belongs to
	cfg     *Config
	cfgErr  error
	tok     *Token
	failErr error
	failAt  time.Time
}

// Get returns the config and a token that lives at least Fresh. No config file
// gives nil, nil, nil. When a new token cannot be had, an older one that still
// lives comes back with the error
func (s *Source) Get(ctx context.Context) (*Config, *Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reload(); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	now := s.Client.now()
	if s.tok != nil && s.tok.Expires.Sub(now) >= Fresh {
		return s.cfg, s.tok, nil
	}
	if s.failErr != nil && now.Sub(s.failAt) < retryAfter {
		return s.cfg, s.alive(now), s.failErr
	}
	tok, err := s.fetch(ctx)
	if err != nil {
		s.failErr, s.failAt = err, now
		return s.cfg, s.alive(now), err
	}
	s.tok, s.failErr = tok, nil
	return s.cfg, tok, nil
}

// alive is the cached token when it still has a minute left
func (s *Source) alive(now time.Time) *Token {
	if s.tok != nil && s.tok.Expires.Sub(now) > time.Minute {
		return s.tok
	}
	return nil
}

func (s *Source) fetch(ctx context.Context) (*Token, error) {
	key, err := ReadKey(s.cfg.KeyPath)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return s.Client.NewToken(ctx, s.cfg, key)
}

// reload rereads the config when the file changed, dropping the cached token
func (s *Source) reload() error {
	st, err := os.Stat(s.Path)
	if err != nil {
		s.cfg, s.tok, s.stamp, s.cfgErr = nil, nil, [2]int64{}, nil
		return err
	}
	stamp := [2]int64{st.ModTime().UnixNano(), st.Size()}
	if stamp == s.stamp {
		return s.cfgErr
	}
	s.stamp, s.tok, s.failErr = stamp, nil, nil
	s.cfg, s.cfgErr = Load(s.Path)
	return s.cfgErr
}
