package mapdata

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
)

const (
	pe32Magic     = 0x10b
	pe32PlusMagic = 0x20b
)

type peLayout struct {
	checksumOffset          int64
	securityDirectoryOffset int64
	certificateOffset       int64
	certificateSize         int64
}

type byteRange struct {
	start int64
	end   int64
}

func readPELayout(file *os.File, fileSize int64) (peLayout, error) {
	var layout peLayout
	if fileSize < 64 {
		return layout, errors.New("executable is too small for a PE header")
	}
	dos := make([]byte, 64)
	if _, err := file.ReadAt(dos, 0); err != nil {
		return layout, err
	}
	if string(dos[:2]) != "MZ" {
		return layout, errors.New("target does not have a DOS executable header")
	}
	peOffset := int64(binary.LittleEndian.Uint32(dos[0x3c:0x40]))
	if peOffset < 64 || peOffset > fileSize-24 {
		return layout, errors.New("PE header offset is outside the executable")
	}
	header := make([]byte, 24)
	if _, err := file.ReadAt(header, peOffset); err != nil {
		return layout, err
	}
	if string(header[:4]) != "PE\x00\x00" {
		return layout, errors.New("target does not have a PE signature")
	}
	optionalSize := int64(binary.LittleEndian.Uint16(header[20:22]))
	optionalOffset := peOffset + 24
	if optionalSize < 104 || optionalOffset > fileSize-optionalSize {
		return layout, errors.New("PE optional header is truncated")
	}
	optional := make([]byte, optionalSize)
	if _, err := file.ReadAt(optional, optionalOffset); err != nil {
		return layout, err
	}
	var directoryOffset int64
	switch binary.LittleEndian.Uint16(optional[:2]) {
	case pe32Magic:
		directoryOffset = 96
	case pe32PlusMagic:
		directoryOffset = 112
	default:
		return layout, errors.New("unsupported PE optional-header format")
	}
	securityOffset := directoryOffset + 4*8
	if optionalSize < securityOffset+8 || optionalSize < 68 {
		return layout, errors.New("PE security directory is truncated")
	}
	layout.checksumOffset = optionalOffset + 64
	layout.securityDirectoryOffset = optionalOffset + securityOffset
	layout.certificateOffset = int64(binary.LittleEndian.Uint32(optional[securityOffset : securityOffset+4]))
	layout.certificateSize = int64(binary.LittleEndian.Uint32(optional[securityOffset+4 : securityOffset+8]))
	if (layout.certificateOffset == 0) != (layout.certificateSize == 0) {
		return layout, errors.New("PE certificate directory is incomplete")
	}
	if layout.certificateOffset != 0 &&
		(layout.certificateOffset < 0 || layout.certificateSize < 8 ||
			layout.certificateOffset > fileSize-layout.certificateSize) {
		return layout, errors.New("PE certificate directory is outside the executable")
	}
	return layout, nil
}

func validPECertificateTable(file *os.File, offset, size int64) bool {
	if offset <= 0 || size < 8 {
		return false
	}
	position := int64(0)
	for position < size {
		if size-position < 8 {
			return false
		}
		header := make([]byte, 8)
		if _, err := file.ReadAt(header, offset+position); err != nil {
			return false
		}
		length := int64(binary.LittleEndian.Uint32(header[:4]))
		revision := binary.LittleEndian.Uint16(header[4:6])
		certificateType := binary.LittleEndian.Uint16(header[6:8])
		if length < 8 || length > size-position || revision != 0x0200 || certificateType == 0 {
			return false
		}
		position += (length + 7) &^ 7
	}
	return position == size
}

// normalizedExecutableDigest follows the Authenticode exclusions that may
// change after map packing: checksum, certificate directory, and certificate
// bytes. This lets signtool append a certificate after the protected trailer
// without invalidating the executable-bound map key.
func normalizedExecutableDigest(file *os.File, prefixBytes int64) ([sha256.Size]byte, peLayout, error) {
	var empty [sha256.Size]byte
	if prefixBytes <= 0 {
		return empty, peLayout{}, errors.New("executable prefix is empty")
	}
	stat, err := file.Stat()
	if err != nil {
		return empty, peLayout{}, err
	}
	if prefixBytes > stat.Size() {
		return empty, peLayout{}, errors.New("executable prefix exceeds the file size")
	}
	layout, err := readPELayout(file, stat.Size())
	if err != nil {
		return empty, peLayout{}, err
	}
	ranges := []byteRange{
		{start: layout.checksumOffset, end: layout.checksumOffset + 4},
		{start: layout.securityDirectoryOffset, end: layout.securityDirectoryOffset + 8},
	}
	if layout.certificateOffset > 0 && layout.certificateOffset < prefixBytes {
		end := layout.certificateOffset + layout.certificateSize
		if end > prefixBytes {
			return empty, peLayout{}, errors.New("PE certificate overlaps the protected map overlay")
		}
		ranges = append(ranges, byteRange{start: layout.certificateOffset, end: end})
	}
	sort.Slice(ranges, func(i, j int) bool { return ranges[i].start < ranges[j].start })

	hash := sha256.New()
	position := int64(0)
	zeros := make([]byte, 32*1024)
	for _, current := range ranges {
		if current.start < position || current.end > prefixBytes {
			return empty, peLayout{}, errors.New("PE digest exclusion is outside the executable prefix")
		}
		if err := copyFileRange(hash, file, position, current.start-position); err != nil {
			return empty, peLayout{}, err
		}
		if err := writeZeros(hash, zeros, current.end-current.start); err != nil {
			return empty, peLayout{}, err
		}
		position = current.end
	}
	if err := copyFileRange(hash, file, position, prefixBytes-position); err != nil {
		return empty, peLayout{}, err
	}
	var digest [sha256.Size]byte
	copy(digest[:], hash.Sum(nil))
	return digest, layout, nil
}

func copyFileRange(destination io.Writer, file *os.File, offset, length int64) error {
	if length < 0 {
		return errors.New("negative executable digest range")
	}
	if length == 0 {
		return nil
	}
	if _, err := io.CopyN(destination, io.NewSectionReader(file, offset, length), length); err != nil {
		return fmt.Errorf("hash executable range: %w", err)
	}
	return nil
}

func writeZeros(destination io.Writer, buffer []byte, length int64) error {
	for length > 0 {
		chunk := int64(len(buffer))
		if length < chunk {
			chunk = length
		}
		if _, err := destination.Write(buffer[:chunk]); err != nil {
			return err
		}
		length -= chunk
	}
	return nil
}
