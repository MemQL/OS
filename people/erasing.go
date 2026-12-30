package people

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"syscall"

	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/OS/internal/erasing"
)

// The app stores nothing of its own. It deletes the files of what somebody uploaded, whichever
// app they uploaded it in.
func init() {
	erasing.Register("people", erasing.Answer{Files: true, Erases: deletesTheirFiles})
}

// uploads is where in the instance's file store an uploaded file is (v1:common:attachment).
const uploads = "spaces/"

// deletesTheirFiles deletes each file that a record of theirs names, in any version. The name
// comes from the person, so only a place for uploads counts, and a file that a record of
// somebody else names too stays with them. A file that is gone already is no error.
func deletesTheirFiles(ctx context.Context, tx *sql.Tx, person string, _ []string) error {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT payload->>'blobUrl' FROM "MemoryNodes" AS mine
		WHERE concept = 'v1:common:attachment' AND payload->>'uploadedBy' IN ($1, $2) AND payload->>'blobUrl' LIKE $3
		AND NOT EXISTS (SELECT 1 FROM "MemoryNodes" AS other WHERE other.concept = 'v1:common:attachment'
			AND other.payload->>'blobUrl' = mine.payload->>'blobUrl' AND other.payload->>'uploadedBy' NOT IN ($1, $2))`,
		person, erasing.UserKind+":"+person, uploads+"%")
	if err != nil {
		return err
	}
	defer rows.Close()
	var files []string
	for rows.Next() {
		var file string
		if err := rows.Scan(&file); err != nil {
			return err
		}
		files = append(files, file)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return deleteFiles(os.Getenv(filestore.EnvDir), files)
}

// deleteFiles deletes these files of the store in dir. Neither a name nor a link on the way
// reaches a file outside the place for uploads.
func deleteFiles(dir string, files []string) error {
	var inside []string
	for _, file := range files {
		if rest, ok := strings.CutPrefix(file, uploads); ok && filestore.ValidKey(file) {
			inside = append(inside, rest)
		}
	}
	if len(inside) == 0 {
		return nil
	}
	if strings.TrimSpace(dir) == "" {
		return filestore.ErrNotConfigured
	}
	store, err := os.OpenRoot(strings.TrimSpace(dir))
	if err != nil {
		return fmt.Errorf("open the file store: %w", err)
	}
	defer store.Close()
	place, err := store.OpenRoot(strings.TrimSuffix(uploads, "/"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("open the place for uploads: %w", err)
	}
	defer place.Close()
	for _, file := range inside {
		if is, err := place.Lstat(file); err == nil && is.IsDir() {
			continue // it names no file
		}
		if err := place.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			return fmt.Errorf("delete an uploaded file: %w", err)
		}
	}
	return nil
}
