// Package backup keeps copies of a person's files in a folder elsewhere, a drive or a
// network folder, encrypted (the owner, 2026-12-23): system-backup's store.
//
// The folder holds system-backup/ with:
//
//	key.json         how the key comes from the passphrase (Argon2id), and a check
//	chunks/ab/abcd…  pieces of files, each compressed (zstd) then sealed (AES-256-GCM),
//	                 named by a keyed hash of what they hold, so a piece kept once is
//	                 never kept again, and the names say nothing of the files
//	snapshots/NAME   each copy: every file's path, mode, time and pieces, sealed
//
// Files are cut where their content says (a rolling hash), so a change in a file
// leaves the pieces around it as they were. Everything needs the passphrase: without
// it, the folder is noise.
package backup

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	zstd "goframework.io/codecs-compress-zstd"
	argon2 "goframework.io/cryptography-kdf-argon2"
)

// Folder is the store's folder inside the place chosen.
const Folder = "system-backup"

// ErrPassphrase is a passphrase that is not the store's.
var ErrPassphrase = errors.New("that is not the passphrase of this backup")

// ErrNoStore is a place with no backup in it.
var ErrNoStore = errors.New("there is no backup there")

// keyFile is key.json.
type keyFile struct {
	Version int    `json:"version"`
	Salt    []byte `json:"salt"`
	Memory  uint32 `json:"memory"` // KiB
	Passes  uint32 `json:"passes"`
	Lanes   uint32 `json:"lanes"`
	Check   []byte `json:"check"` // "system-backup", sealed
}

const checkWords = "system-backup"

// Store is a backup opened with its passphrase.
type Store struct {
	dir   string // …/system-backup
	aead  cipher.AEAD
	idKey []byte
}

// Init makes a new store in place, sealed with the passphrase.
func Init(place, passphrase string) (*Store, error) {
	if passphrase == "" {
		return nil, errors.New("a passphrase is needed")
	}
	dir := filepath.Join(place, Folder)
	if _, err := os.Stat(filepath.Join(dir, "key.json")); err == nil {
		return nil, fmt.Errorf("%s has a backup already", place)
	}
	k := keyFile{Version: 1, Salt: make([]byte, 16), Memory: 64 << 10, Passes: 3, Lanes: 4}
	rand.Read(k.Salt)
	s, err := k.open(dir, passphrase)
	if err != nil {
		return nil, err
	}
	k.Check = s.seal([]byte(checkWords))
	for _, sub := range []string{"chunks", "snapshots"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return nil, err
		}
	}
	data, _ := json.MarshalIndent(k, "", "  ")
	return s, writeFile(filepath.Join(dir, "key.json"), data)
}

// Open opens the store in place with its passphrase.
func Open(place, passphrase string) (*Store, error) {
	dir := filepath.Join(place, Folder)
	data, err := os.ReadFile(filepath.Join(dir, "key.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoStore
	}
	if err != nil {
		return nil, err
	}
	var k keyFile
	if err := json.Unmarshal(data, &k); err != nil {
		return nil, fmt.Errorf("key.json: %w", err)
	}
	if k.Version != 1 || k.Memory > 1<<20 || k.Passes > 16 || k.Lanes > 64 {
		return nil, errors.New("key.json asks what this version does not do")
	}
	s, err := k.open(dir, passphrase)
	if err != nil {
		return nil, err
	}
	if words, err := s.unseal(k.Check); err != nil || string(words) != checkWords {
		return nil, ErrPassphrase
	}
	return s, nil
}

func (k keyFile) open(dir, passphrase string) (*Store, error) {
	key, err := argon2.Key(argon2.Params{Type: argon2.ID, Memory: k.Memory, Passes: k.Passes, Lanes: k.Lanes},
		argon2.Input{Password: []byte(passphrase), Salt: k.Salt}, 64)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key[:32])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Store{dir: dir, aead: aead, idKey: key[32:]}, nil
}

func (s *Store) seal(plain []byte) []byte {
	nonce := make([]byte, s.aead.NonceSize(), s.aead.NonceSize()+len(plain)+s.aead.Overhead())
	rand.Read(nonce)
	return s.aead.Seal(nonce, nonce, plain, nil)
}

func (s *Store) unseal(sealed []byte) ([]byte, error) {
	n := s.aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("damaged: too short")
	}
	plain, err := s.aead.Open(nil, sealed[:n], sealed[n:], nil)
	if err != nil {
		return nil, errors.New("damaged, or not of this backup")
	}
	return plain, nil
}

// id names a piece by what it holds, under the store's key.
func (s *Store) id(data []byte) string {
	m := hmac.New(sha256.New, s.idKey)
	m.Write(data)
	return hex.EncodeToString(m.Sum(nil))
}

func (s *Store) chunkPath(id string) string { return filepath.Join(s.dir, "chunks", id[:2], id) }

// put keeps a piece, unless it is kept already, and says its name and whether it was new.
func (s *Store) put(data []byte) (id string, added int64, err error) {
	id = s.id(data)
	name := s.chunkPath(id)
	if _, err := os.Stat(name); err == nil {
		return id, 0, nil
	}
	sealed := s.seal(zstd.Encode(nil, data))
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return "", 0, err
	}
	return id, int64(len(sealed)), writeFile(name, sealed)
}

// get reads a piece back, and checks that it is what was kept.
func (s *Store) get(id string) ([]byte, error) {
	if len(id) != 64 {
		return nil, fmt.Errorf("piece %q: not a name", id)
	}
	sealed, err := os.ReadFile(s.chunkPath(id))
	if err != nil {
		return nil, fmt.Errorf("piece %s: %w", id[:12], err)
	}
	packed, err := s.unseal(sealed)
	if err != nil {
		return nil, fmt.Errorf("piece %s: %w", id[:12], err)
	}
	data, err := zstd.Decode(nil, packed)
	if err != nil {
		return nil, fmt.Errorf("piece %s: %w", id[:12], err)
	}
	if s.id(data) != id {
		return nil, fmt.Errorf("piece %s: damaged", id[:12])
	}
	return data, nil
}

// writeFile writes whole or not at all.
func writeFile(name string, data []byte) error {
	tmp := name + ".new"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, name)
}
