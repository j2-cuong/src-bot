package mapdata

import (
	"bytes"
	"compress/zlib"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"

	"kiemthe/bot-platform/bot-runtime/buildsecret"
)

const (
	protectedMapMagic              = "KTMAPDB2"
	protectedMapNonceBytes         = 12
	protectedMapKeyIDBytes         = 16
	protectedMapTrailerSize        = len(protectedMapMagic) + 8 + 8 + 8 + protectedMapNonceBytes + sha256.Size + sha256.Size + protectedMapKeyIDBytes
	protectedMapMaxBytes           = 512 << 20
	protectedMapMaxExecutableBytes = 1 << 30
	protectedMapTrailerSearchBytes = 1 << 20
	protectedMapKeyDomain          = "kiemthe-mapdata-executable-key-v2\x00"
)

var ErrProtectedMapMissing = errors.New("protected map database is not embedded")

var (
	ErrProtectedMapKeyNotGenerated = buildsecret.ErrNotGenerated
	ErrProtectedMapKeyMismatch     = errors.New("protected map build key does not match the executable")
)

// ProtectedMapInfo describes the authenticated database overlay attached to
// one exact loginprobe executable build.
type ProtectedMapInfo struct {
	PlainBytes       int64
	ProtectedBytes   int64
	ExecutableBytes  int64
	SHA256           [sha256.Size]byte
	ExecutableSHA256 [sha256.Size]byte
	KeyID            [protectedMapKeyIDBytes]byte
}

type protectedMapRecord struct {
	info          ProtectedMapInfo
	nonce         [protectedMapNonceBytes]byte
	trailer       []byte
	trailerOffset int64
}

type protectedMapKey interface {
	Marker() string
	ID() [protectedMapKeyIDBytes]byte
	Derive(domain string, context ...[]byte) [32]byte
}

// AppendProtectedDatabase validates a stable SQLite snapshot, encrypts it with
// the per-build key generated before compiling loginprobe, and appends the
// authenticated record to the PE overlay. It never modifies the source DB.
func AppendProtectedDatabase(executablePath, databasePath string) (ProtectedMapInfo, error) {
	key, err := buildsecret.Load()
	if err != nil {
		return ProtectedMapInfo{}, err
	}
	defer key.Clear()
	return appendProtectedDatabase(executablePath, databasePath, key, true)
}

func appendProtectedDatabase(executablePath, databasePath string, key protectedMapKey, requireMarker bool) (ProtectedMapInfo, error) {
	var empty ProtectedMapInfo
	database, err := readValidatedMapDatabase(databasePath)
	if err != nil {
		return empty, err
	}
	defer clear(database)

	executable, err := os.OpenFile(executablePath, os.O_RDWR, 0)
	if err != nil {
		return empty, err
	}
	defer executable.Close()
	stat, err := executable.Stat()
	if err != nil {
		return empty, err
	}
	if !stat.Mode().IsRegular() || stat.Size() <= 0 || stat.Size() > protectedMapMaxExecutableBytes {
		return empty, errors.New("target executable is not a non-empty regular file")
	}
	if _, probeErr := locateProtectedMapRecord(executable); probeErr == nil {
		return empty, errors.New("executable already contains protected map data")
	} else if !errors.Is(probeErr, ErrProtectedMapMissing) {
		return empty, probeErr
	}
	if requireMarker {
		found, err := executableContains(executable, stat.Size(), []byte(key.Marker()))
		if err != nil {
			return empty, err
		}
		if !found {
			return empty, ErrProtectedMapKeyMismatch
		}
	}
	executableDigest, _, err := normalizedExecutableDigest(executable, stat.Size())
	if err != nil {
		return empty, fmt.Errorf("hash executable for map protection: %w", err)
	}

	var compressed bytes.Buffer
	writer, err := zlib.NewWriterLevel(&compressed, zlib.BestCompression)
	if err != nil {
		return empty, err
	}
	if _, err := writer.Write(database); err != nil {
		writer.Close()
		return empty, err
	}
	if err := writer.Close(); err != nil {
		return empty, err
	}
	defer clear(compressed.Bytes())

	derivedKey := key.Derive(protectedMapKeyDomain, executableDigest[:])
	defer clear(derivedKey[:])
	block, err := aes.NewCipher(derivedKey[:])
	if err != nil {
		return empty, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return empty, err
	}
	if aead.NonceSize() != protectedMapNonceBytes {
		return empty, errors.New("unexpected AES-GCM nonce size")
	}
	var nonce [protectedMapNonceBytes]byte
	if _, err := io.ReadFull(rand.Reader, nonce[:]); err != nil {
		return empty, err
	}
	databaseDigest := sha256.Sum256(database)
	protectedBytes := int64(len(compressed.Bytes()) + aead.Overhead())
	if protectedBytes <= 0 || protectedBytes > protectedMapMaxBytes {
		return empty, fmt.Errorf("protected map database exceeds %d bytes", protectedMapMaxBytes)
	}
	info := ProtectedMapInfo{
		PlainBytes:       int64(len(database)),
		ProtectedBytes:   protectedBytes,
		ExecutableBytes:  stat.Size(),
		SHA256:           databaseDigest,
		ExecutableSHA256: executableDigest,
		KeyID:            key.ID(),
	}
	trailer := marshalProtectedMapTrailer(info, nonce)
	sealed := aead.Seal(nil, nonce[:], compressed.Bytes(), trailer)
	defer clear(sealed)

	originalSize := stat.Size()
	rollback := true
	defer func() {
		if rollback {
			_ = executable.Truncate(originalSize)
			_ = executable.Sync()
		}
	}()
	if _, err := executable.WriteAt(sealed, originalSize); err != nil {
		return empty, err
	}
	if _, err := executable.WriteAt(trailer, originalSize+int64(len(sealed))); err != nil {
		return empty, err
	}
	if err := executable.Sync(); err != nil {
		return empty, err
	}
	rollback = false
	return info, nil
}

// OpenProtectedLibrary authenticates the executable overlay, decrypts it in
// memory, and hands a private SQLite-owned copy to the runtime library.
func OpenProtectedLibrary(executablePath string, maxLoadedMaps int) (*Library, LibraryStats, ProtectedMapInfo, error) {
	key, err := buildsecret.Load()
	if err != nil {
		return nil, LibraryStats{}, ProtectedMapInfo{}, err
	}
	defer key.Clear()
	database, info, err := readProtectedDatabase(executablePath, key)
	if err != nil {
		return nil, LibraryStats{}, ProtectedMapInfo{}, err
	}
	defer clear(database)
	library, stats, err := OpenLibraryBytes(database, maxLoadedMaps)
	if err != nil {
		return nil, LibraryStats{}, ProtectedMapInfo{}, err
	}
	return library, stats, info, nil
}

func readProtectedDatabase(executablePath string, key protectedMapKey) ([]byte, ProtectedMapInfo, error) {
	var emptyInfo ProtectedMapInfo
	executable, err := os.Open(executablePath)
	if err != nil {
		return nil, emptyInfo, err
	}
	defer executable.Close()
	record, err := locateProtectedMapRecord(executable)
	if err != nil {
		return nil, emptyInfo, err
	}
	keyID := key.ID()
	if subtle.ConstantTimeCompare(record.info.KeyID[:], keyID[:]) != 1 {
		return nil, emptyInfo, ErrProtectedMapKeyMismatch
	}
	executableDigest, _, err := normalizedExecutableDigest(executable, record.info.ExecutableBytes)
	if err != nil {
		return nil, emptyInfo, fmt.Errorf("authenticate executable for map protection: %w", err)
	}
	if subtle.ConstantTimeCompare(executableDigest[:], record.info.ExecutableSHA256[:]) != 1 {
		return nil, emptyInfo, errors.New("protected map executable checksum mismatch")
	}
	sealed := make([]byte, record.info.ProtectedBytes)
	if _, err := executable.ReadAt(sealed, record.info.ExecutableBytes); err != nil {
		return nil, emptyInfo, err
	}
	defer clear(sealed)
	derivedKey := key.Derive(protectedMapKeyDomain, executableDigest[:])
	defer clear(derivedKey[:])
	block, err := aes.NewCipher(derivedKey[:])
	if err != nil {
		return nil, emptyInfo, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, emptyInfo, err
	}
	compressed, err := aead.Open(nil, record.nonce[:], sealed, record.trailer)
	if err != nil {
		return nil, emptyInfo, errors.New("protected map authentication failed")
	}
	defer clear(compressed)
	reader, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, emptyInfo, fmt.Errorf("open protected map compression: %w", err)
	}
	database, readErr := io.ReadAll(io.LimitReader(reader, record.info.PlainBytes+1))
	closeErr := reader.Close()
	if readErr != nil {
		return nil, emptyInfo, readErr
	}
	if closeErr != nil {
		clear(database)
		return nil, emptyInfo, closeErr
	}
	if int64(len(database)) != record.info.PlainBytes {
		clear(database)
		return nil, emptyInfo, errors.New("protected map database length mismatch")
	}
	if len(database) < 16 || string(database[:16]) != "SQLite format 3\x00" {
		clear(database)
		return nil, emptyInfo, errors.New("protected map database has an invalid SQLite header")
	}
	digest := sha256.Sum256(database)
	if subtle.ConstantTimeCompare(digest[:], record.info.SHA256[:]) != 1 {
		clear(database)
		return nil, emptyInfo, errors.New("protected map database checksum mismatch")
	}
	return database, record.info, nil
}

func marshalProtectedMapTrailer(info ProtectedMapInfo, nonce [protectedMapNonceBytes]byte) []byte {
	trailer := make([]byte, protectedMapTrailerSize)
	copy(trailer, protectedMapMagic)
	offset := len(protectedMapMagic)
	binary.LittleEndian.PutUint64(trailer[offset:offset+8], uint64(info.PlainBytes))
	offset += 8
	binary.LittleEndian.PutUint64(trailer[offset:offset+8], uint64(info.ProtectedBytes))
	offset += 8
	binary.LittleEndian.PutUint64(trailer[offset:offset+8], uint64(info.ExecutableBytes))
	offset += 8
	copy(trailer[offset:offset+protectedMapNonceBytes], nonce[:])
	offset += protectedMapNonceBytes
	copy(trailer[offset:offset+sha256.Size], info.SHA256[:])
	offset += sha256.Size
	copy(trailer[offset:offset+sha256.Size], info.ExecutableSHA256[:])
	offset += sha256.Size
	copy(trailer[offset:], info.KeyID[:])
	return trailer
}

func parseProtectedMapTrailer(trailer []byte) (protectedMapRecord, error) {
	var record protectedMapRecord
	if len(trailer) != protectedMapTrailerSize || string(trailer[:len(protectedMapMagic)]) != protectedMapMagic {
		return record, ErrProtectedMapMissing
	}
	offset := len(protectedMapMagic)
	plainBytes := binary.LittleEndian.Uint64(trailer[offset : offset+8])
	offset += 8
	protectedBytes := binary.LittleEndian.Uint64(trailer[offset : offset+8])
	offset += 8
	executableBytes := binary.LittleEndian.Uint64(trailer[offset : offset+8])
	offset += 8
	if plainBytes == 0 || plainBytes > protectedMapMaxBytes ||
		protectedBytes == 0 || protectedBytes > protectedMapMaxBytes ||
		executableBytes == 0 || executableBytes > protectedMapMaxExecutableBytes {
		return record, errors.New("protected map trailer exceeds safety limits")
	}
	record.info.PlainBytes = int64(plainBytes)
	record.info.ProtectedBytes = int64(protectedBytes)
	record.info.ExecutableBytes = int64(executableBytes)
	copy(record.nonce[:], trailer[offset:offset+protectedMapNonceBytes])
	offset += protectedMapNonceBytes
	copy(record.info.SHA256[:], trailer[offset:offset+sha256.Size])
	offset += sha256.Size
	copy(record.info.ExecutableSHA256[:], trailer[offset:offset+sha256.Size])
	offset += sha256.Size
	copy(record.info.KeyID[:], trailer[offset:])
	record.trailer = append([]byte(nil), trailer...)
	return record, nil
}

func locateProtectedMapRecord(executable *os.File) (protectedMapRecord, error) {
	var empty protectedMapRecord
	stat, err := executable.Stat()
	if err != nil {
		return empty, err
	}
	if stat.Size() < int64(protectedMapTrailerSize) {
		return empty, ErrProtectedMapMissing
	}
	boundary := stat.Size()
	if layout, layoutErr := readPELayout(executable, stat.Size()); layoutErr == nil &&
		layout.certificateOffset > 0 && layout.certificateOffset+layout.certificateSize == stat.Size() &&
		validPECertificateTable(executable, layout.certificateOffset, layout.certificateSize) {
		boundary = layout.certificateOffset
	}
	searchStart := boundary - protectedMapTrailerSearchBytes
	if searchStart < 0 {
		searchStart = 0
	}
	tail := make([]byte, boundary-searchStart)
	if _, err := executable.ReadAt(tail, searchStart); err != nil {
		return empty, err
	}
	for index := bytes.LastIndex(tail, []byte(protectedMapMagic)); index >= 0; index = bytes.LastIndex(tail[:index], []byte(protectedMapMagic)) {
		trailerOffset := searchStart + int64(index)
		trailerEnd := trailerOffset + int64(protectedMapTrailerSize)
		if trailerEnd > boundary || boundary-trailerEnd > 7 {
			continue
		}
		if boundary > trailerEnd {
			padding := make([]byte, boundary-trailerEnd)
			if _, err := executable.ReadAt(padding, trailerEnd); err != nil {
				return empty, err
			}
			if !bytes.Equal(padding, make([]byte, len(padding))) {
				continue
			}
		}
		trailer := make([]byte, protectedMapTrailerSize)
		if _, err := executable.ReadAt(trailer, trailerOffset); err != nil {
			return empty, err
		}
		record, err := parseProtectedMapTrailer(trailer)
		if err != nil {
			if errors.Is(err, ErrProtectedMapMissing) {
				continue
			}
			return empty, err
		}
		if record.info.ExecutableBytes > trailerOffset ||
			record.info.ProtectedBytes != trailerOffset-record.info.ExecutableBytes {
			return empty, errors.New("protected map trailer has an invalid overlay range")
		}
		record.trailerOffset = trailerOffset
		return record, nil
	}
	return empty, ErrProtectedMapMissing
}

func executableContains(file *os.File, size int64, needle []byte) (bool, error) {
	if len(needle) == 0 {
		return false, nil
	}
	const chunkSize = 256 * 1024
	overlap := len(needle) - 1
	buffer := make([]byte, chunkSize+overlap)
	carried := 0
	offset := int64(0)
	for offset < size {
		readSize := chunkSize
		if remaining := size - offset; remaining < int64(readSize) {
			readSize = int(remaining)
		}
		n, err := file.ReadAt(buffer[carried:carried+readSize], offset)
		if err != nil && !errors.Is(err, io.EOF) {
			return false, err
		}
		total := carried + n
		if bytes.Contains(buffer[:total], needle) {
			return true, nil
		}
		offset += int64(n)
		if n == 0 {
			break
		}
		carried = overlap
		if carried > total {
			carried = total
		}
		copy(buffer[:carried], buffer[total-carried:total])
	}
	return false, nil
}
