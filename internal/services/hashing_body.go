package services

import (
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"io"
	"os"
)

// hashingBody is an upload body that hashes the file while the SDK reads it.
// The SDK can read the body more than once and seek in it: to get the length,
// to sign the payload, and to send it again after a failure. The hash holds
// the first hashed bytes of the file, and only a read at that position adds
// to it. A seek to the start clears the hash, so the hash is of the last
// attempt that read the file from the start.
type hashingBody struct {
	file   *os.File
	hash   hash.Hash
	pos    int64
	hashed int64
}

func newHashingBody(file *os.File) *hashingBody {
	return &hashingBody{file: file, hash: sha256.New()}
}

func (b *hashingBody) Read(p []byte) (int, error) {
	n, err := b.file.Read(p)
	if b.pos == b.hashed {
		b.hash.Write(p[:n])
		b.hashed += int64(n)
	}
	b.pos += int64(n)
	return n, err
}

func (b *hashingBody) Seek(offset int64, whence int) (int64, error) {
	pos, err := b.file.Seek(offset, whence)
	if err != nil {
		return pos, err
	}
	if pos == 0 {
		b.hash.Reset()
		b.hashed = 0
	}
	b.pos = pos
	return pos, nil
}

// sum returns the size and the hex SHA-256 of the file. It reads the part of
// the file that is not in the hash yet.
func (b *hashingBody) sum() (int64, string, error) {
	if _, err := b.Seek(b.hashed, io.SeekStart); err != nil {
		return 0, "", err
	}
	if _, err := io.Copy(io.Discard, b); err != nil {
		return 0, "", err
	}
	return b.hashed, hex.EncodeToString(b.hash.Sum(nil)), nil
}

// HashPartlyReadFileForTesting reads the first n bytes of the file through an
// upload body, and then returns the size and the hash of the body.
func HashPartlyReadFileForTesting(path string, n int64) (int64, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = file.Close() }()
	body := newHashingBody(file)
	if _, err := io.CopyN(io.Discard, body, n); err != nil {
		return 0, "", err
	}
	return body.sum()
}
