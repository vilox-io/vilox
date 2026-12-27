package devicestream

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
)

const logCompressionThreshold = 256 * 1024

// The reader is the single writer. Compact on leaving an attempt, so a
// batch never needs all of its completed attempts' raw logs at once.
// Readers keep seeing the original until the gzip file is complete.
func compressLog(path string) error {
	input, err := os.Open(path)
	if err != nil {
		return err
	}
	defer input.Close()
	tmp := path + ".gz.tmp"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := errors.Join(writeMember(out, input), out.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp, path+".gz"); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return errors.Join(err, os.Remove(path+".gz"))
	}
	return nil
}

func writeMember(dst io.Writer, src io.Reader) error {
	w, err := gzip.NewWriterLevel(dst, gzip.BestSpeed)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, src)
	return errors.Join(err, w.Close())
}

// A delayed timestamp can point back to a compacted attempt. Publish each
// late burst as a complete gzip member. A short append must leave earlier
// members readable, including when the disk fills during this write.
func appendMember(file *os.File, data []byte) error {
	var member bytes.Buffer
	if err := writeMember(&member, bytes.NewReader(data)); err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if _, err = file.Write(member.Bytes()); err != nil {
		return errors.Join(err, file.Truncate(info.Size()))
	}
	return nil
}
