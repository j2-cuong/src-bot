package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"kiemthe/bot-platform/bot-runtime/machineprotect"
)

const desiredStateVersion = 1

var desiredStatePurpose = []byte("kiemthe.bot.loginprobe.desired-active.v1")

type desiredStateRecord struct {
	Version            int      `json:"version"`
	CatalogFingerprint string   `json:"catalog_fingerprint"`
	Usernames          []string `json:"usernames"`
}

type desiredStateStore struct {
	mu          sync.RWMutex
	path        string
	fingerprint string
	partition   *shardPartition
	usernames   map[string]struct{}
}

// prepareDesiredStateFleet runs only on shard 0, before its admin/broker port
// opens. The supervisor therefore cannot start the remaining shards until one
// complete current-generation partition is durable. Old files are retained so
// a crash in the middle is convergent: the next shard-0 start unions them again
// and finishes every target file.
func prepareDesiredStateFleet(basePath, fingerprint string, partition *shardPartition) error {
	if partition == nil || partition.config.Index != 0 {
		return nil
	}
	ready, err := desiredStateFleetReady(basePath, fingerprint, partition)
	if err != nil {
		return err
	}
	if ready {
		return nil
	}

	paths, err := desiredStateCandidatePaths(basePath)
	if err != nil {
		return err
	}
	union := make(map[string]struct{})
	for _, path := range paths {
		record, readErr := readDesiredStateRecord(path)
		if readErr != nil {
			return fmt.Errorf("read desired-active migration source %q: %w", path, readErr)
		}
		for _, username := range record.Usernames {
			username = strings.ToLower(strings.TrimSpace(username))
			if username == "" {
				continue
			}
			if _, found := partition.ownerUsername(username); found {
				union[username] = struct{}{}
			}
		}
	}

	byShard := make([][]string, partition.config.Count)
	for username := range union {
		owner, found := partition.ownerUsername(username)
		if !found || owner < 0 || owner >= len(byShard) {
			continue
		}
		byShard[owner] = append(byShard[owner], username)
	}
	for index := range byShard {
		sort.Strings(byShard[index])
		path := desiredStatePathForShard(basePath, index, partition.config.Count)
		if err := writeDesiredStateRecord(path, fingerprint, byShard[index]); err != nil {
			return fmt.Errorf("write desired-active shard %d/%d: %w", index, partition.config.Count, err)
		}
	}
	fmt.Printf("DESIRED_STATE_FLEET_MIGRATED fingerprint=%s shards=%d usernames=%d\n",
		fingerprint, partition.config.Count, len(union))
	return nil
}

func desiredStateFleetReady(basePath, fingerprint string, partition *shardPartition) (bool, error) {
	for index := 0; index < partition.config.Count; index++ {
		path := desiredStatePathForShard(basePath, index, partition.config.Count)
		record, err := readDesiredStateRecord(path)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("validate desired-active shard %d/%d: %w", index, partition.config.Count, err)
		}
		if record.CatalogFingerprint != fingerprint {
			return false, nil
		}
		for _, username := range record.Usernames {
			owner, found := partition.ownerUsername(username)
			if !found || owner != index {
				return false, nil
			}
		}
	}
	return true, nil
}

func desiredStateCandidatePaths(basePath string) ([]string, error) {
	paths := make([]string, 0, 8)
	if _, err := os.Stat(basePath); err == nil {
		paths = append(paths, basePath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	matches, err := filepath.Glob(basePath + ".shard-*-of-*")
	if err != nil {
		return nil, err
	}
	paths = append(paths, matches...)
	sort.Strings(paths)
	return paths, nil
}

func desiredStatePathForShard(basePath string, index, count int) string {
	if count <= 1 {
		return basePath
	}
	return fmt.Sprintf("%s.shard-%02d-of-%02d", basePath, index, count)
}

func openDesiredStateStore(path, fingerprint string, partition *shardPartition) (*desiredStateStore, error) {
	store := &desiredStateStore{
		path:        path,
		fingerprint: fingerprint,
		partition:   partition,
		usernames:   make(map[string]struct{}),
	}
	record, err := readDesiredStateRecord(path)
	if errors.Is(err, os.ErrNotExist) {
		if partition != nil && partition.config.Count > 1 && partition.config.Index != 0 {
			return nil, errors.New("desired-active shard state is not initialized; start shard 0 first")
		}
		return store, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read desired-active state: %w", err)
	}
	if record.CatalogFingerprint != fingerprint {
		return nil, errors.New("desired-active state requires shard-0 fleet migration")
	}
	for _, username := range record.Usernames {
		username = strings.ToLower(strings.TrimSpace(username))
		if username == "" {
			continue
		}
		if partition == nil || !partition.ownsUsername(username) {
			return nil, fmt.Errorf("desired-active state contains an account outside this shard")
		}
		store.usernames[username] = struct{}{}
	}
	return store, nil
}

func readDesiredStateRecord(path string) (desiredStateRecord, error) {
	protected, err := os.ReadFile(path)
	if err != nil {
		return desiredStateRecord{}, err
	}
	plaintext, err := machineprotect.Unprotect(protected, desiredStatePurpose)
	if err != nil {
		return desiredStateRecord{}, fmt.Errorf("decrypt desired-active state: %w", err)
	}
	var record desiredStateRecord
	if err := json.Unmarshal(plaintext, &record); err != nil {
		return desiredStateRecord{}, fmt.Errorf("decode desired-active state: %w", err)
	}
	if record.Version != desiredStateVersion {
		return desiredStateRecord{}, errors.New("desired-active state version is unsupported")
	}
	return record, nil
}

func (store *desiredStateStore) Mark(username string) error {
	return store.MarkMany([]string{username})
}

func (store *desiredStateStore) MarkMany(usernames []string) error {
	if store == nil {
		return errors.New("desired-active store is unavailable")
	}
	normalized := make([]string, 0, len(usernames))
	for _, username := range usernames {
		username = strings.ToLower(strings.TrimSpace(username))
		if username == "" || store.partition == nil || !store.partition.ownsUsername(username) {
			return errors.New("account is not owned by this shard")
		}
		normalized = append(normalized, username)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	added := make([]string, 0, len(normalized))
	for _, username := range normalized {
		if _, exists := store.usernames[username]; exists {
			continue
		}
		store.usernames[username] = struct{}{}
		added = append(added, username)
	}
	if len(added) == 0 {
		return nil
	}
	if err := store.saveLocked(); err != nil {
		for _, username := range added {
			delete(store.usernames, username)
		}
		return err
	}
	return nil
}

// Reset xoá toàn bộ sổ desired-active và ghi xuống đĩa ngay.
//
// Dùng đúng một chỗ: lúc tiến trình khởi động. Xem ghi chú tại nơi gọi trong
// application.go — mỗi lần chạy loginprobe.exe là một phiên vận hành mới và
// số lượng bot phải được gọi lại bằng lệnh GM.
func (store *desiredStateStore) Reset() error {
	if store == nil {
		return errors.New("desired-active store is unavailable")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.usernames) == 0 {
		return nil
	}
	previous := store.usernames
	store.usernames = make(map[string]struct{})
	if err := store.saveLocked(); err != nil {
		store.usernames = previous
		return err
	}
	return nil
}

func (store *desiredStateStore) List() []string {
	if store == nil {
		return nil
	}
	store.mu.RLock()
	result := make([]string, 0, len(store.usernames))
	for username := range store.usernames {
		result = append(result, username)
	}
	store.mu.RUnlock()
	sort.Strings(result)
	return result
}

func (store *desiredStateStore) saveLocked() error {
	usernames := make([]string, 0, len(store.usernames))
	for username := range store.usernames {
		usernames = append(usernames, username)
	}
	sort.Strings(usernames)
	return writeDesiredStateRecord(store.path, store.fingerprint, usernames)
}

func writeDesiredStateRecord(path, fingerprint string, usernames []string) error {
	record := desiredStateRecord{
		Version:            desiredStateVersion,
		CatalogFingerprint: fingerprint,
		Usernames:          usernames,
	}
	plaintext, err := json.Marshal(record)
	if err != nil {
		return err
	}
	protected, err := machineprotect.Protect(plaintext, desiredStatePurpose)
	if err != nil {
		return err
	}
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(directory, ".loginprobe-desired-*.tmp")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		return err
	}
	if _, err := temporary.Write(protected); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return replaceDesiredStateFile(temporaryPath, path)
}
