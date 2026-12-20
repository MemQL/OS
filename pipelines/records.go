package pipelines

import (
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
)

// Hold the checked directory open for the run. Subsequent path changes must
// never send a new result to a different directory.
type runRecords struct {
	root *os.Root
	dir  *os.File
	lock *os.File
}

func openRecords(path string) (*runRecords, error) {
	if !filepath.IsAbs(path) {
		return nil, recordFailed
	}
	before, err := os.Lstat(path)
	if err != nil || !before.IsDir() {
		return nil, recordFailed
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, recordFailed
	}
	dir, err := root.Open(".")
	if err != nil {
		root.Close()
		return nil, recordFailed
	}
	records := &runRecords{root: root, dir: dir}
	info, err := dir.Stat()
	if err != nil || !os.SameFile(before, info) || !privateDirectory(info) {
		records.close()
		return nil, recordFailed
	}
	return records, nil
}

func privateDirectory(info os.FileInfo) bool {
	return info.IsDir() && info.Mode().Perm() == 0700 && ownedRecords(info)
}

func (s *runRecords) close() {
	if s.lock != nil {
		s.lock.Close()
	}
	s.dir.Close()
	s.root.Close()
}

func (s *runRecords) save(run *PipelineRun) error {
	info, err := s.dir.Stat()
	if err != nil || !privateDirectory(info) {
		return recordFailed
	}
	temp := ".run-" + rand.Text()
	f, err := s.root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return recordFailed
	}
	defer s.root.Remove(temp)
	err = json.NewEncoder(f).Encode(run)
	if err == nil {
		err = f.Sync()
	}
	if f.Close() != nil || err != nil || s.root.Rename(temp, run.ID+".json") != nil || s.dir.Sync() != nil {
		return recordFailed
	}
	return nil
}
