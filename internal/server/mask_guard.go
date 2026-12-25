package server

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// The write side of masking: no change made through hxoad may drop a secret
// from a file, and every allowed change to a file holding one is backed up

// maskBackupKeep is how many backups each workspace keeps
const maskBackupKeep = 50

const maskHowTo = "; 要改这一处请机主在本机编辑, 或在面板删掉这条脱敏规则"

// maskGuard is the write guard of a masked connection, nil when unmasked
func (s *Server) maskGuard(c *reqCtx) writeGuard {
	m := c.mask
	if m == nil {
		return nil
	}
	dir := filepath.Join(s.Store.DataDir(), "mask-backup", c.ws.ID)
	root := c.root
	return func(abs string, old []byte, exists bool, data []byte, remove bool) error {
		return m.guard(old, exists, data, remove, func() error {
			return maskBackup(dir, relTo(root, abs), old, time.Now())
		})
	}
}

// view is the content a connection's versions are computed over: the aliased
// content for a masked one, so no hash of real content ever reaches the AI;
// nil (real content) when unmasked
func (c *reqCtx) view() contentView {
	if c.mask == nil {
		return nil
	}
	return c.mask.Out
}

// maskRestorer turns a masked connection's new file content (alias form) into
// real bytes against the file as it is inside the lock; nil when unmasked
func (c *reqCtx) restorer() restorer {
	m := c.mask
	if m == nil {
		return nil
	}
	return func(old []byte, exists bool, n []byte) ([]byte, error) {
		if !exists {
			return m.literal(n)
		}
		return m.restore(old, n)
	}
}

// guard is the decision of maskGuard; backup runs only for a change it allows.
// Aliases may stand in a file as plain text (they coexist, see restore); what
// is guarded is the secrets
func (m *maskSet) guard(old []byte, exists bool, data []byte, remove bool, backup func() error) error {
	if err := m.guardSecrets(old, exists, data, remove, backup); err != nil {
		return err
	}
	if !remove {
		m.markWritten(data)
	}
	return nil
}

func (m *maskSet) guardSecrets(old []byte, exists bool, data []byte, remove bool, backup func() error) error {
	if !exists {
		return nil
	}
	oc := m.counts(old)
	held := false
	for i, n := range oc {
		if n == 0 {
			continue
		}
		held = true
		if remove {
			return maskDenied(i, "这个文件含明文, 不能删除"+maskHowTo)
		}
		if got := m.out.from[i].count(data); got < n {
			return maskDenied(i, fmt.Sprintf("这次修改会让明文从 %d 处减到 %d 处", n, got)+maskHowTo)
		}
	}
	if !held || bytes.Equal(old, data) {
		return nil
	}
	if err := backup(); err != nil {
		return maskErrf(proto.CodeDenied, "含明文的文件改动前备份失败, 已拒绝: "+err.Error())
	}
	return nil
}

// maskBackup copies a file's old content under dir and keeps the newest maskBackupKeep
func maskBackup(dir, rel string, old []byte, now time.Time) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	name := now.UTC().Format("20060102T150405.000000000") + "-" + strings.ReplaceAll(rel, "/", "__")
	if err := os.WriteFile(filepath.Join(dir, name), old, 0o600); err != nil {
		return err
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for len(names) > maskBackupKeep {
		os.Remove(filepath.Join(dir, names[0]))
		names = names[1:]
	}
	return nil
}

// tarFile maps one file going into a tar: the name always, text content too;
// skip is set for a binary file that holds a secret
func (m *maskSet) tarFile(name string, data []byte) (string, []byte, bool) {
	name = m.OutS(name)
	if data == nil {
		return name, nil, false
	}
	if isBinary(data) {
		return name, data, m.secretIn(data) >= 0
	}
	return name, m.Out(data), false
}

// outData maps file bytes bound for the AI outside JSON strings; ok is false
// for a binary file that holds a secret, which must not be sent at all
func (m *maskSet) outData(b []byte) ([]byte, bool) {
	if isBinary(b) {
		return b, m.secretIn(b) < 0
	}
	return m.Out(b), true
}
