package ghapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// PoolFile is how hxoad spreads GitHub reads over the Apps and the owner's own gh login
const PoolFile = "gh-pool.json"

// DefaultOwnerReserve is the share of the owner's rate limit kept for the owner's own use
const DefaultOwnerReserve = 0.2

// Pool is gh-pool.json. Every field has a default, so no file is a pool of all Apps and the owner
type Pool struct {
	OwnerReserve *float64           `json:"owner_reserve,omitempty"` // 0..1, nil is DefaultOwnerReserve
	NoOwner      bool               `json:"no_owner,omitempty"`      // keep the owner's login out of the pool
	Weights      map[string]float64 `json:"weights,omitempty"`       // member name ("app:<slug>", "owner") to weight, default 1
}

// Reserve is the owner's reserve with its default
func (p *Pool) Reserve() float64 {
	if p == nil || p.OwnerReserve == nil {
		return DefaultOwnerReserve
	}
	return *p.OwnerReserve
}

func (p *Pool) check() error {
	if r := p.Reserve(); r < 0 || r > 1 {
		return fmt.Errorf("owner_reserve 要在 0 到 1 之间, 收到 %v", r)
	}
	for k, w := range p.Weights {
		if w <= 0 {
			return fmt.Errorf("%s 的权重要大于 0, 收到 %v", k, w)
		}
	}
	return nil
}

// LoadPool reads gh-pool.json from dir; no file is the default pool
func LoadPool(dir string) (*Pool, error) {
	b, err := os.ReadFile(filepath.Join(dir, PoolFile))
	if errors.Is(err, fs.ErrNotExist) {
		return &Pool{}, nil
	}
	if err != nil {
		return nil, err
	}
	var p Pool
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("%s: %w", PoolFile, err)
	}
	return &p, p.check()
}

// SavePool writes gh-pool.json into dir
func SavePool(dir string, p *Pool) error {
	if err := p.check(); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(p, "", "  ")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, PoolFile)
	if err := os.WriteFile(path+".tmp", append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}
