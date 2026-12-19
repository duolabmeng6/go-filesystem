// Package uploadbody prepares replayable request bodies of known length.
package uploadbody

import (
	"bytes"
	"context"
	"io"
	"os"
)

const memoryLimit = 8 << 10

type stream struct {
	ctx context.Context
	src io.Reader
}

func (s stream) Read(p []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := s.src.Read(p)
	if canceled := s.ctx.Err(); canceled != nil {
		return 0, canceled
	}
	return n, err
}

// TakeUploadBytes transfers the entire remaining payload to the caller.
// The slice must stay immutable until the upload ends. A nil slice with
// no error leaves the reader untouched and requests normal streaming.
type bufferedUpload interface {
	TakeUploadBytes() ([]byte, error)
}

// The caller retains the immutable backing file until the upload finishes.
// Returning nil without error leaves the input untouched for normal spooling.
type stagedSection interface {
	TakeUploadSection() (*io.SectionReader, error)
}

// Spool buffers at most memoryLimit+1 bytes of payload before switching to disk.
// The caller owns the returned cleanup function, but never the source reader.
func Spool(ctx context.Context, source io.Reader, pattern string) (io.ReadSeeker, int64, func(), error) {
	if buffered, ok := source.(bufferedUpload); ok {
		if err := ctx.Err(); err != nil {
			return nil, 0, nil, err
		}
		data, err := buffered.TakeUploadBytes()
		if err != nil {
			return nil, 0, nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, 0, nil, err
		}
		if data != nil {
			return bytes.NewReader(data), int64(len(data)), func() {}, nil
		}
	}
	if staged, ok := source.(stagedSection); ok {
		if err := ctx.Err(); err != nil {
			return nil, 0, nil, err
		}
		section, err := staged.TakeUploadSection()
		if err != nil {
			return nil, 0, nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, 0, nil, err
		}
		if section != nil {
			if _, err := section.Seek(0, io.SeekStart); err != nil {
				return nil, 0, nil, err
			}
			return section, section.Size(), func() {}, nil
		}
	}
	r := stream{ctx, source}
	var prefix bytes.Buffer
	n, err := prefix.ReadFrom(io.LimitReader(r, memoryLimit+1))
	if err != nil {
		return nil, 0, nil, err
	}
	if n <= memoryLimit {
		return bytes.NewReader(prefix.Bytes()), n, func() {}, nil
	}
	f, err := os.CreateTemp("", pattern)
	if err != nil {
		return nil, 0, nil, err
	}
	cleanup := func() { _ = f.Close(); _ = os.Remove(f.Name()) }
	size, err := prefix.WriteTo(f)
	if err == nil {
		// Reuse the drained buffer rather than allocate another copy buffer.
		buf := prefix.AvailableBuffer()
		rest, copyErr := io.CopyBuffer(struct{ io.Writer }{f}, r, buf[:cap(buf)])
		size += rest
		err = copyErr
	}
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		cleanup()
		return nil, 0, nil, err
	}
	return f, size, cleanup, nil
}
