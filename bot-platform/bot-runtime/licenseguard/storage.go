package licenseguard

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"kiemthe/bot-platform/bot-runtime/machineprotect"
)

var (
	installationPurpose = []byte("kiemthe/bot-platform/license-install/v1")
	statePurpose        = []byte("kiemthe/bot-platform/license-state/v1")
)

type filePaths struct {
	directory  string
	install    string
	activation string
	license    string
	state      string
}

func resolvePaths(directory string) (filePaths, error) {
	if directory == "" {
		return filePaths{}, errors.New("license directory is required")
	}
	absolute, err := filepath.Abs(directory)
	if err != nil {
		return filePaths{}, fmt.Errorf("resolve license directory: %w", err)
	}
	if err := os.MkdirAll(absolute, 0o700); err != nil {
		return filePaths{}, fmt.Errorf("create license directory: %w", err)
	}
	return filePaths{
		directory:  absolute,
		install:    filepath.Join(absolute, InstallationFileName),
		activation: filepath.Join(absolute, ActivationRequestFileName),
		license:    filepath.Join(absolute, LicenseFileName),
		state:      filepath.Join(absolute, StateFileName),
	}, nil
}

func readLimited(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("file %q exceeds %d bytes", path, limit)
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("file %q exceeds %d bytes", path, limit)
	}
	return data, nil
}

func readProtectedJSON(path string, purpose []byte, destination any) error {
	protected, err := readLimited(path, maximumProtectedFileSize)
	if err != nil {
		return err
	}
	plaintext, err := machineprotect.Unprotect(protected, purpose)
	if err != nil {
		return fmt.Errorf("%w: decrypt protected data: %v", ErrProtectedStateInvalid, err)
	}
	defer clear(plaintext)
	if err := decodeStrict(plaintext, destination); err != nil {
		return fmt.Errorf("%w: decode protected data: %v", ErrProtectedStateInvalid, err)
	}
	return nil
}

func writeProtectedJSON(path string, purpose []byte, value any) error {
	plaintext, err := marshalJSON(value)
	if err != nil {
		return err
	}
	defer clear(plaintext)
	protected, err := machineprotect.Protect(plaintext, purpose)
	if err != nil {
		return err
	}
	return writeAtomic(path, protected, 0o600)
}

func marshalJSON(value any) ([]byte, error) {
	data, err := jsonMarshal(value)
	if err != nil {
		return nil, err
	}
	if len(data) > maximumProtectedFileSize {
		return nil, errors.New("encoded state exceeds the size limit")
	}
	return data, nil
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(directory, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	keepTemporary := true
	defer func() {
		_ = temporary.Close()
		if keepTemporary {
			_ = os.Remove(temporaryPath)
		}
	}()
	if err := temporary.Chmod(mode); err != nil {
		return err
	}
	if _, err := temporary.Write(data); err != nil {
		return err
	}
	if err := temporary.Sync(); err != nil {
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := replaceProtectedFile(temporaryPath, path); err != nil {
		return err
	}
	if err := syncProtectedDirectory(directory); err != nil {
		return err
	}
	keepTemporary = false
	return nil
}
