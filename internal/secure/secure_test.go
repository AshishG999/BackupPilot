package secure

import (
	"bytes"
	"crypto/rand"
	"io"
	"testing"
)

func TestStreamRoundTrip(t *testing.T) {
	for _, size := range []int{0, 1, chunkSize - 1, chunkSize, chunkSize + 1, 3*chunkSize + 17} {
		data := make([]byte, size)
		rand.Read(data)
		var buf bytes.Buffer
		w, err := NewEncryptWriter(&buf, "correct horse battery")
		if err != nil {
			t.Fatal(err)
		}
		// write in odd-sized pieces
		for p := data; len(p) > 0; {
			n := min(len(p), 7777)
			w.Write(p[:n])
			p = p[n:]
		}
		w.Close()
		enc := buf.Bytes()
		r, err := NewDecryptReader(bytes.NewReader(enc), "correct horse battery")
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("size %d: roundtrip failed: %v", size, err)
		}
		// wrong passphrase
		r, _ = NewDecryptReader(bytes.NewReader(enc), "wrong")
		if _, err := io.ReadAll(r); err == nil {
			t.Fatalf("size %d: wrong passphrase accepted", size)
		}
		// truncation must be detected
		if size > chunkSize {
			r, _ = NewDecryptReader(bytes.NewReader(enc[:len(enc)-(chunkSize/2)]), "correct horse battery")
			if _, err := io.ReadAll(r); err == nil {
				t.Fatalf("size %d: truncation not detected", size)
			}
			// dropping a whole trailing chunk must be detected too
			full := chunkSize + 16
			hdr := len(streamMagic) + saltLen + prefixLen
			cut := enc[:hdr+full]
			r, _ = NewDecryptReader(bytes.NewReader(cut), "correct horse battery")
			if _, err := io.ReadAll(r); err == nil {
				t.Fatalf("size %d: dropped chunk not detected", size)
			}
		}
	}
}

func TestBoxAndPassword(t *testing.T) {
	b, _ := NewBox(RandomBytes(32))
	ct := b.Seal([]byte("s3cret"), "a")
	if pt, err := b.Open(ct, "a"); err != nil || string(pt) != "s3cret" {
		t.Fatal("box roundtrip")
	}
	if _, err := b.Open(ct, "b"); err == nil {
		t.Fatal("aad not enforced")
	}
	h := HashPassword("hunter2hunter2")
	if !VerifyPassword("hunter2hunter2", h) || VerifyPassword("nope", h) {
		t.Fatal("argon2 verify")
	}
}
