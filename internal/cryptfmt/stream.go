package cryptfmt

import (
	"context"
	"crypto/cipher"
	"errors"
	"fmt"
	"io"
	"strings"
)

// EncryptReader turns plaintext into a v1 ciphertext stream. Each Read returns
// at most one 64 KiB record, matching the frozen reader's bounded reads.
type EncryptReader struct {
	ctx     context.Context
	cipher  *Cipher
	src     io.Reader
	remaining int64
	declared int64
	hasSize bool
	header  []byte
	aead    cipher.AEAD
	number  uint64
	block   []byte
	pending []byte
	offset  int
	done    bool
	err     error
}

// NewEncryptReader wraps src. When plaintextSize is non-nil the declared length
// must match the source exactly, including EOF.
func NewEncryptReader(ctx context.Context, c *Cipher, src io.Reader, plaintextSize *int64) (*EncryptReader, error) {
	if plaintextSize != nil {
		if _, err := EncryptedSize(*plaintextSize); err != nil {
			return nil, err
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	header, err := randomBytes(SaltSize)
	if err != nil {
		return nil, err
	}
	header = append([]byte(Magic), header...)
	aead, err := c.fileCipher(header)
	if err != nil {
		return nil, err
	}
	reader := &EncryptReader{ctx: ctx, cipher: c, src: src, header: header, aead: aead}
	if plaintextSize != nil {
		reader.hasSize = true
		reader.declared = *plaintextSize
		reader.remaining = *plaintextSize
	}
	reader.pending = header
	return reader, nil
}

// Size is the exact ciphertext length for a declared plaintext size, if known.
func (r *EncryptReader) Size() (int64, bool) {
	if !r.hasSize {
		return 0, false
	}
	size, err := EncryptedSize(r.declared)
	if err != nil {
		return 0, false
	}
	return size, true
}

// Read returns ciphertext, never more than one record per call.
func (r *EncryptReader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	for {
		if r.offset < len(r.pending) {
			limit := ChunkSize
			if len(p) < limit {
				limit = len(p)
			}
			n := copy(p[:limit], r.pending[r.offset:])
			r.offset += n
			if r.offset == len(r.pending) {
				r.pending, r.offset = nil, 0
			}
			return n, nil
		}
		if r.done {
			return 0, io.EOF
		}
		if err := r.refill(); err != nil {
			r.err = err
			return 0, err
		}
	}
}

func (r *EncryptReader) refill() error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	want := ChunkSize + 1 - len(r.block)
	if r.hasSize {
		remainingPlusOne := r.remaining + 1
		if remainingPlusOne < int64(want) {
			want = int(remainingPlusOne)
		}
	}
	if want <= 0 {
		return fmt.Errorf("%w: source length differs from plaintext_size", ErrInvalidBackupData)
	}
	buf := make([]byte, want)
	n, readErr := r.src.Read(buf)
	if n < 0 || n > want {
		return errors.New("expected a blocking bounded binary source")
	}
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if readErr != nil && readErr != io.EOF {
		return readErr
	}
	data := buf[:n]
	if r.hasSize {
		r.remaining -= int64(n)
		if r.remaining < 0 || (n == 0 && r.remaining > 0) {
			return fmt.Errorf("%w: source length differs from plaintext_size", ErrInvalidBackupData)
		}
	}
	if n == 0 {
		record, err := r.seal(r.block, true)
		if err != nil {
			return err
		}
		r.block = nil
		r.pending = record
		r.done = true
		return nil
	}
	r.block = append(r.block, data...)
	if len(r.block) > ChunkSize {
		record, err := r.seal(r.block[:ChunkSize], false)
		if err != nil {
			return err
		}
		r.number++
		kept := make([]byte, len(r.block)-ChunkSize)
		copy(kept, r.block[ChunkSize:])
		r.block = kept
		r.pending = record
	}
	return nil
}

func (r *EncryptReader) seal(plain []byte, final bool) ([]byte, error) {
	return r.aead.Seal(nil, nonce(r.number, final), plain, r.header), nil
}

// DecryptWriter accepts ciphertext fragments and writes plaintext to dst. Only
// Finish (a successful EOF check) releases a single-record file, so a truncated
// or corrupt stream never becomes a complete file.
type DecryptWriter struct {
	ctx    context.Context
	cipher *Cipher
	dst    io.Writer
	header []byte
	aead   cipher.AEAD
	buf    []byte
	number uint64
	closed bool
}

// NewDecryptWriter returns a writer for dst.
func NewDecryptWriter(ctx context.Context, c *Cipher, dst io.Writer) *DecryptWriter {
	if ctx == nil {
		ctx = context.Background()
	}
	return &DecryptWriter{ctx: ctx, cipher: c, dst: dst}
}

// Write accepts ciphertext fragments.
func (w *DecryptWriter) Write(p []byte) (int, error) {
	if w.closed {
		return 0, errors.New("ciphertext writer is no longer active")
	}
	size := len(p)
	for len(p) > 0 {
		if err := w.ctx.Err(); err != nil {
			return 0, err
		}
		if w.aead != nil && len(w.buf) == RecordSize {
			// Only the presence of another byte rules out a final record.
			if err := w.release(false); err != nil {
				return 0, err
			}
		}
		limit := HeaderSize
		if w.aead != nil {
			limit = RecordSize
		}
		take := limit - len(w.buf)
		if take > len(p) {
			take = len(p)
		}
		w.buf = append(w.buf, p[:take]...)
		p = p[take:]
		if w.aead == nil && len(w.buf) == HeaderSize {
			header := append([]byte(nil), w.buf...)
			if !strings.HasPrefix(string(header), Magic) {
				w.closed = true
				return 0, fmt.Errorf("%w: invalid or unsupported backup header", ErrInvalidBackupData)
			}
			aead, err := w.cipher.fileCipher(header)
			if err != nil {
				w.closed = true
				return 0, err
			}
			w.header, w.aead, w.buf = header, aead, w.buf[:0]
		}
	}
	return size, nil
}

func (w *DecryptWriter) release(final bool) error {
	if len(w.buf) < TagSize || (w.number > 0 && len(w.buf) == TagSize) {
		w.closed = true
		return fmt.Errorf("%w: missing final record", ErrInvalidBackupData)
	}
	plain, err := w.aead.Open(nil, nonce(w.number, final), w.buf, w.header)
	if err != nil {
		w.closed = true
		return fmt.Errorf("%w: record authentication failed", ErrInvalidBackupData)
	}
	if len(plain) > 0 {
		if _, err := w.dst.Write(plain); err != nil {
			w.closed = true
			return err
		}
	}
	w.buf = w.buf[:0]
	w.number++
	return nil
}

// Finish authenticates the final record and completes the stream.
func (w *DecryptWriter) Finish() error {
	if w.closed {
		return errors.New("ciphertext writer is no longer active")
	}
	w.closed = true
	if err := w.ctx.Err(); err != nil {
		return err
	}
	if w.aead == nil {
		return fmt.Errorf("%w: incomplete backup header", ErrInvalidBackupData)
	}
	return w.release(true)
}

// Close is Finish for io.WriteCloser callers.
func (w *DecryptWriter) Close() error { return w.Finish() }

// EncryptStream writes the whole ciphertext for src into dst.
func EncryptStream(ctx context.Context, c *Cipher, dst io.Writer, src io.Reader, plaintextSize *int64) error {
	reader, err := NewEncryptReader(ctx, c, src, plaintextSize)
	if err != nil {
		return err
	}
	_, err = io.CopyBuffer(dst, reader, make([]byte, ChunkSize))
	return err
}

// DecryptStream writes the whole plaintext for src into dst.
func DecryptStream(ctx context.Context, c *Cipher, dst io.Writer, src io.Reader) error {
	writer := NewDecryptWriter(ctx, c, dst)
	if _, err := io.CopyBuffer(writer, src, make([]byte, ChunkSize)); err != nil {
		return err
	}
	return writer.Finish()
}
