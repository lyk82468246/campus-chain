package storage

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sync"

	"campus-chain/internal/core"
)

const (
	blockRecordMagic   uint32 = 0x424C4B33 // "BLK3"
	mempoolRecordMagic uint32 = 0x4D504C33 // "MPL3"
	recordHeaderSize          = 12         // magic(4) + len(4) + crc32(4)
	maxRecordBytes            = 32 * 1024 * 1024
)

// Store provides node-isolated, CRC32-verified binary persistence.
// Each node uses its own data directory containing:
//   - blocks.bin:  append-only framed binary block log (tolerates truncated tail on crash)
//   - mempool.bin: atomic temp+rename snapshot of unconfirmed transactions
type Store struct {
	mu          sync.Mutex
	dir         string
	blocksPath  string
	mempoolPath string
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &Store{
		dir:         dir,
		blocksPath:  filepath.Join(dir, "blocks.bin"),
		mempoolPath: filepath.Join(dir, "mempool.bin"),
	}, nil
}

func (s *Store) Dir() string { return s.dir }

func (s *Store) AppendBlock(blk core.Block) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	payload := blk.MarshalBinary()
	frame := make([]byte, recordHeaderSize+len(payload))
	binary.LittleEndian.PutUint32(frame[0:4], blockRecordMagic)
	binary.LittleEndian.PutUint32(frame[4:8], uint32(len(payload)))
	binary.LittleEndian.PutUint32(frame[8:12], crc32.ChecksumIEEE(payload))
	copy(frame[recordHeaderSize:], payload)

	f, err := os.OpenFile(s.blocksPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(frame); err != nil {
		return err
	}
	return f.Sync()
}

// LoadBlocks replays all CRC32-verified blocks from blocks.bin.
// An incomplete trailing frame (e.g., from an abrupt process crash) is truncated cleanly;
// a complete frame with a corrupted checksum fails loudly.
func (s *Store) LoadBlocks() ([]core.Block, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	f, err := os.OpenFile(s.blocksPath, os.O_RDWR, 0o644)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var blocks []core.Block
	var validOffset int64
	var hdr [recordHeaderSize]byte

	for {
		n, err := io.ReadFull(f, hdr[:])
		if err == io.EOF {
			break
		}
		if err == io.ErrUnexpectedEOF {
			// Incomplete tail header from an interrupted write: truncate cleanly.
			_ = f.Truncate(validOffset)
			break
		}
		if err != nil {
			return nil, err
		}
		if n != recordHeaderSize {
			break
		}
		magic := binary.LittleEndian.Uint32(hdr[0:4])
		size := binary.LittleEndian.Uint32(hdr[4:8])
		wantCRC := binary.LittleEndian.Uint32(hdr[8:12])
		if magic != blockRecordMagic || size > maxRecordBytes {
			return nil, errors.New("corrupted block log header")
		}
		payload := make([]byte, size)
		if _, err := io.ReadFull(f, payload); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				_ = f.Truncate(validOffset)
				break
			}
			return nil, err
		}
		if crc32.ChecksumIEEE(payload) != wantCRC {
			return nil, errors.New("block log CRC32 checksum mismatch")
		}
		blk, err := core.UnmarshalBlock(payload)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, blk)
		validOffset += int64(recordHeaderSize) + int64(size)
	}
	return blocks, nil
}

func (s *Store) SaveMempool(txs []core.Transaction) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Contiguous fixed-stride encoding: [4B count][count * 168B fixed transactions] (0 per-tx allocs).
	payload := make([]byte, 4+len(txs)*core.TxSize)
	binary.LittleEndian.PutUint32(payload[0:4], uint32(len(txs)))
	off := 4
	for i := range txs {
		txs[i].EncodeInto(payload[off : off+core.TxSize])
		off += core.TxSize
	}

	frame := make([]byte, recordHeaderSize+len(payload))
	binary.LittleEndian.PutUint32(frame[0:4], mempoolRecordMagic)
	binary.LittleEndian.PutUint32(frame[4:8], uint32(len(payload)))
	binary.LittleEndian.PutUint32(frame[8:12], crc32.ChecksumIEEE(payload))
	copy(frame[recordHeaderSize:], payload)

	tmp := s.mempoolPath + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(frame); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, s.mempoolPath)
}

func (s *Store) LoadMempool() ([]core.Transaction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	raw, err := os.ReadFile(s.mempoolPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(raw) < recordHeaderSize+4 {
		return nil, errors.New("mempool snapshot truncated")
	}
	magic := binary.LittleEndian.Uint32(raw[0:4])
	size := binary.LittleEndian.Uint32(raw[4:8])
	wantCRC := binary.LittleEndian.Uint32(raw[8:12])
	payload := raw[recordHeaderSize:]
	if magic != mempoolRecordMagic || int(size) != len(payload) || crc32.ChecksumIEEE(payload) != wantCRC {
		return nil, errors.New("mempool snapshot corrupted")
	}
	count := int(binary.LittleEndian.Uint32(payload[0:4]))
	if count > maxRecordBytes/core.TxSize || len(payload) != 4+count*core.TxSize {
		return nil, errors.New("mempool snapshot length mismatch")
	}
	txs := make([]core.Transaction, count)
	off := 4
	for i := 0; i < count; i++ {
		tx, _, err := core.UnmarshalTransaction(payload[off : off+core.TxSize])
		if err != nil {
			return nil, errors.New("mempool transaction decode error")
		}
		txs[i] = tx
		off += core.TxSize
	}
	return txs, nil
}
