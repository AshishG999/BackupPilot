package secure

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Streaming backup-file encryption (format "BPENC1").
//
//	header: magic(6) "BPENC1" | salt(16) | noncePrefix(7)
//	body:   chunks of up to 64 KiB plaintext, each sealed with AES-256-GCM.
//	        nonce = noncePrefix(7) | counter uint32 BE (4) | lastFlag (1)
//
// The counter + last flag prevent chunk reordering, dropping and truncation.
// The key is derived from a user passphrase with Argon2id, so a backup can be
// decrypted anywhere with `backuppilot decrypt` and the passphrase alone.

const (
	streamMagic = "BPENC1"
	chunkSize   = 64 * 1024
	saltLen     = 16
	prefixLen   = 7
)

type encWriter struct {
	dst     io.Writer
	aead    cipher.AEAD
	prefix  []byte
	counter uint32
	buf     []byte
	closed  bool
}

// NewEncryptWriter returns a WriteCloser; Close MUST be called to write the final chunk.
func NewEncryptWriter(dst io.Writer, passphrase string) (io.WriteCloser, error) {
	salt := RandomBytes(saltLen)
	prefix := RandomBytes(prefixLen)
	aead, err := streamAEAD(passphrase, salt)
	if err != nil {
		return nil, err
	}
	hdr := append(append([]byte(streamMagic), salt...), prefix...)
	if _, err := dst.Write(hdr); err != nil {
		return nil, err
	}
	return &encWriter{dst: dst, aead: aead, prefix: prefix, buf: make([]byte, 0, chunkSize)}, nil
}

func streamAEAD(passphrase string, salt []byte) (cipher.AEAD, error) {
	if passphrase == "" {
		return nil, errors.New("empty passphrase")
	}
	block, err := aes.NewCipher(DeriveKey(passphrase, salt))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func nonceFor(prefix []byte, counter uint32, last bool) []byte {
	n := make([]byte, 12)
	copy(n, prefix)
	binary.BigEndian.PutUint32(n[7:11], counter)
	if last {
		n[11] = 1
	}
	return n
}

func (w *encWriter) flush(last bool) error {
	if w.counter == ^uint32(0) {
		return errors.New("stream too large")
	}
	ct := w.aead.Seal(nil, nonceFor(w.prefix, w.counter, last), w.buf, nil)
	w.counter++
	w.buf = w.buf[:0]
	_, err := w.dst.Write(ct)
	return err
}

func (w *encWriter) Write(p []byte) (int, error) {
	if w.closed {
		return 0, errors.New("write after close")
	}
	n := 0
	for len(p) > 0 {
		if len(w.buf) == chunkSize { // only flush a full chunk once more data arrives
			if err := w.flush(false); err != nil {
				return n, err
			}
		}
		c := copy(w.buf[len(w.buf):chunkSize], p)
		w.buf = w.buf[:len(w.buf)+c]
		p = p[c:]
		n += c
	}
	return n, nil
}

func (w *encWriter) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	return w.flush(true)
}

type decReader struct {
	src     *bufio.Reader
	aead    cipher.AEAD
	prefix  []byte
	counter uint32
	plain   []byte
	done    bool
	ctBuf   []byte
}

// IsEncryptedStream reports whether the header looks like a BPENC1 stream.
func IsEncryptedStream(header []byte) bool {
	return len(header) >= len(streamMagic) && string(header[:len(streamMagic)]) == streamMagic
}

func NewDecryptReader(src io.Reader, passphrase string) (io.Reader, error) {
	hdr := make([]byte, len(streamMagic)+saltLen+prefixLen)
	if _, err := io.ReadFull(src, hdr); err != nil {
		return nil, fmt.Errorf("read header: %w", err)
	}
	if !IsEncryptedStream(hdr) {
		return nil, errors.New("not a BackupPilot encrypted stream")
	}
	salt := hdr[len(streamMagic) : len(streamMagic)+saltLen]
	aead, err := streamAEAD(passphrase, salt)
	if err != nil {
		return nil, err
	}
	return &decReader{
		src:    bufio.NewReaderSize(src, chunkSize+64),
		aead:   aead,
		prefix: append([]byte(nil), hdr[len(streamMagic)+saltLen:]...),
		ctBuf:  make([]byte, chunkSize+aead.Overhead()),
	}, nil
}

func (r *decReader) Read(p []byte) (int, error) {
	for len(r.plain) == 0 {
		if r.done {
			return 0, io.EOF
		}
		n, err := io.ReadFull(r.src, r.ctBuf)
		last := false
		switch {
		case err == io.ErrUnexpectedEOF || err == io.EOF:
			last = true
		case err != nil:
			return 0, err
		default:
			if _, perr := r.src.Peek(1); perr == io.EOF {
				last = true
			}
		}
		if n < r.aead.Overhead() {
			return 0, errors.New("encrypted stream truncated")
		}
		pt, oerr := r.aead.Open(r.ctBuf[:0:0], nonceFor(r.prefix, r.counter, last), r.ctBuf[:n], nil)
		if oerr != nil {
			return 0, errors.New("decryption failed: wrong passphrase or corrupted/truncated file")
		}
		r.counter++
		r.plain = pt
		r.done = last
	}
	c := copy(p, r.plain)
	r.plain = r.plain[c:]
	return c, nil
}
