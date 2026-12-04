package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// Store menyimpan data di folder biasa (tanpa database):
//
//	data/watches.json          daftar pantauan
//	data/history/<id>.jsonl    riwayat harga tiap pantauan (1 baris = 1 pengecekan)
//	data/alerts.jsonl          log reminder yang terkirim
type Store struct {
	mu      sync.Mutex
	dir     string
	watches map[string]*Watch
}

var ErrNotFound = errors.New("pantauan tidak ditemukan")

func OpenStore(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "history"), 0o755); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, watches: map[string]*Watch{}}
	b, err := os.ReadFile(filepath.Join(dir, "watches.json"))
	if err == nil {
		var list []*Watch
		if err := json.Unmarshal(b, &list); err != nil {
			return nil, err
		}
		for _, w := range list {
			s.watches[w.ID] = w
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return s, nil
}

func newID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Store) List() []Watch {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Watch, 0, len(s.watches))
	for _, w := range s.watches {
		out = append(out, *w)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (s *Store) Get(id string) (Watch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.watches[id]
	if !ok {
		return Watch{}, ErrNotFound
	}
	return *w, nil
}

func (s *Store) FindByKey(key string) (Watch, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range s.watches {
		if w.Key() == key {
			return *w, true
		}
	}
	return Watch{}, false
}

func (s *Store) Save(w Watch) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if w.ID == "" {
		w.ID = newID()
	}
	s.watches[w.ID] = &w
	return s.persist()
}

func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.watches[id]; !ok {
		return ErrNotFound
	}
	delete(s.watches, id)
	os.Remove(s.historyPath(id))
	return s.persist()
}

func (s *Store) persist() error {
	list := make([]*Watch, 0, len(s.watches))
	for _, w := range s.watches {
		list = append(list, w)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].CreatedAt.Before(list[j].CreatedAt) })
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(s.dir, "watches.json.tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(s.dir, "watches.json"))
}

func (s *Store) historyPath(id string) string {
	return filepath.Join(s.dir, "history", filepath.Base(id)+".jsonl")
}

func appendJSONL(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}

func (s *Store) AppendSnapshot(snap Snapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return appendJSONL(s.historyPath(snap.WatchID), snap)
}

// History mengembalikan riwayat pengecekan (paling lama dulu), maksimal `limit` terakhir.
func (s *Store) History(id string, limit int) ([]Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return readJSONL[Snapshot](s.historyPath(id), limit, nil)
}

func (s *Store) AppendAlert(a Alert) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return appendJSONL(filepath.Join(s.dir, "alerts.jsonl"), a)
}

// Alerts mengembalikan log reminder (paling baru dulu).
func (s *Store) Alerts(watchID string, limit int) ([]Alert, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keep func(Alert) bool
	if watchID != "" {
		keep = func(a Alert) bool { return a.WatchID == watchID }
	}
	list, err := readJSONL[Alert](filepath.Join(s.dir, "alerts.jsonl"), limit, keep)
	for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
		list[i], list[j] = list[j], list[i]
	}
	return list, err
}

func readJSONL[T any](path string, limit int, keep func(T) bool) ([]T, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return []T{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := []T{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 16*1024*1024)
	for sc.Scan() {
		var v T
		if json.Unmarshal(sc.Bytes(), &v) != nil {
			continue
		}
		if keep != nil && !keep(v) {
			continue
		}
		out = append(out, v)
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, sc.Err()
}
