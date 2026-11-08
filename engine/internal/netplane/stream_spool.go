package netplane

import (
	"errors"
	"io"
	"os"

	"dev.vilox/engine/internal/digest"
)

var (
	errStreamSpoolWrite     = errors.New("NETWORK_STREAM_SPOOL_WRITE_FAILED")
	errStreamSpoolRead      = errors.New("NETWORK_STREAM_SPOOL_READ_FAILED")
	errStreamSpoolIntegrity = errors.New("NETWORK_STREAM_SPOOL_INTEGRITY_FAILED")
)

// One unlinked file belongs to one stream publisher. Producer writes are
// serialized by streamCapture.mu; the worker reads immutable, disjoint ranges.
// These bytes are not published evidence until the existing stage commits.
// A process exit closes the unlinked file and leaves the open flow unresolved.
type streamSpool struct {
	file *os.File
	size int64
}

func (s *streamCapture) spoolBatchLocked(batch *streamBatch) error {
	scope := &rewriteScope{pool: s.record.n.captureMemory, workspace: s.record.l.workspaceID}
	defer scope.close()
	body, err := batch.encoded(scope)
	if err != nil {
		return err
	}
	if err := s.spool.append(s.record.n.DB.Root, batch, body); err != nil {
		return err
	}
	// Keep only the already charged descriptor, including original offset,
	// length, hash and frame bounds. Forwarding never waits on the DB publisher.
	s.releasePayload(batch)
	return nil
}

func (spool *streamSpool) append(directory string, batch *streamBatch, body []byte) error {
	if spool.file == nil {
		file, err := os.CreateTemp(directory, ".network-stream-*")
		if err != nil {
			return errors.Join(errStreamSpoolWrite, err)
		}
		if err := os.Remove(file.Name()); err != nil {
			return errors.Join(errStreamSpoolWrite, err, file.Close(), os.Remove(file.Name()))
		}
		spool.file = file
	}
	offset := spool.size
	n, err := spool.file.WriteAt(body, offset)
	spool.size += int64(n)
	if err != nil {
		return errors.Join(errStreamSpoolWrite, err)
	}
	if n != len(body) {
		return errors.Join(errStreamSpoolWrite, io.ErrShortWrite)
	}
	batch.spoolOffset, batch.spoolSize, batch.spoolHash = offset, len(body), digest.Hash(body)
	return nil
}

func (spool *streamSpool) read(batch *streamBatch, scope *rewriteScope) ([]byte, error) {
	buffer := scope.buffer()
	if !buffer.reserve(batch.spoolSize) {
		return nil, errRewriteMemory
	}
	buffer.data = buffer.data[:batch.spoolSize]
	if _, err := spool.file.ReadAt(buffer.Bytes(), batch.spoolOffset); err != nil {
		return nil, errors.Join(errStreamSpoolRead, err)
	}
	if digest.Hash(buffer.Bytes()) != batch.spoolHash {
		return nil, errStreamSpoolIntegrity
	}
	return buffer.Bytes(), nil
}

func (spool *streamSpool) close() error {
	if spool.file == nil {
		return nil
	}
	return spool.file.Close()
}
