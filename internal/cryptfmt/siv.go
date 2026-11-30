package cryptfmt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/subtle"
	"errors"
)

// SIV implements AES-SIV (RFC 5297) for 256/384/512-bit keys, the pure Go peer
// of the AESSIV primitive used by the frozen backup format.
type SIV struct {
	mac cipher.Block
	enc cipher.Block
}

// NewSIV builds an AES-SIV instance from a 32, 48 or 64 byte key.
func NewSIV(key []byte) (*SIV, error) {
	switch len(key) {
	case 32, 48, 64:
	default:
		return nil, errors.New("AESSIV key must be 256, 384, or 512 bits.")
	}
	half := len(key) / 2
	mac, err := aes.NewCipher(key[:half])
	if err != nil {
		return nil, err
	}
	enc, err := aes.NewCipher(key[half:])
	if err != nil {
		return nil, err
	}
	return &SIV{mac: mac, enc: enc}, nil
}

// Seal returns the 16-byte synthetic IV followed by the AES-CTR ciphertext.
func (s *SIV) Seal(plaintext []byte, associated ...[]byte) ([]byte, error) {
	if len(associated) > 126 {
		return nil, errors.New("AESSIV supports at most 126 associated data items.")
	}
	iv := s.s2v(plaintext, associated)
	out := make([]byte, 16+len(plaintext))
	copy(out, iv)
	s.ctr(iv, plaintext, out[16:])
	return out, nil
}

// Open authenticates and decrypts a value produced by Seal.
func (s *SIV) Open(sealed []byte, associated ...[]byte) ([]byte, error) {
	if len(associated) > 126 {
		return nil, errors.New("AESSIV supports at most 126 associated data items.")
	}
	if len(sealed) < 16 {
		return nil, ErrInvalidTag
	}
	plain := make([]byte, len(sealed)-16)
	s.ctr(sealed[:16], sealed[16:], plain)
	expected := s.s2v(plain, associated)
	if subtle.ConstantTimeCompare(sealed[:16], expected) != 1 {
		return nil, ErrInvalidTag
	}
	return plain, nil
}

func (s *SIV) ctr(iv, in, out []byte) {
	if len(in) == 0 {
		return
	}
	q := make([]byte, 16)
	copy(q, iv)
	q[8] &= 0x7f
	q[12] &= 0x7f
	cipher.NewCTR(s.enc, q).XORKeyStream(out, in)
}

func (s *SIV) s2v(data []byte, associated [][]byte) []byte {
	digest := cmac(s.mac, make([]byte, 16))
	for _, item := range associated {
		digest = xorBytes(dbl(digest), cmac(s.mac, item))
	}
	var final []byte
	if len(data) >= 16 {
		final = make([]byte, len(data))
		copy(final, data)
		xorInto(final[len(data)-16:], digest)
	} else {
		padded := make([]byte, 16)
		copy(padded, data)
		padded[len(data)] = 0x80
		final = xorBytes(dbl(digest), padded)
	}
	return cmac(s.mac, final)
}

// cmac is AES-CMAC (RFC 4493) over one key.
func cmac(block cipher.Block, msg []byte) []byte {
	bs := block.BlockSize()
	zero := make([]byte, bs)
	l := make([]byte, bs)
	block.Encrypt(l, zero)
	k1 := dbl(l)
	k2 := dbl(k1)

	n := (len(msg) + bs - 1) / bs
	if n == 0 {
		n = 1
	}
	var last []byte
	if len(msg) > 0 && len(msg)%bs == 0 {
		last = append([]byte(nil), msg[(n-1)*bs:]...)
		xorInto(last, k1)
	} else {
		tail := msg[(n-1)*bs:]
		last = make([]byte, bs)
		copy(last, tail)
		last[len(tail)] = 0x80
		xorInto(last, k2)
	}
	x := make([]byte, bs)
	for i := 0; i < n-1; i++ {
		xorInto(x, msg[i*bs:(i+1)*bs])
		block.Encrypt(x, x)
	}
	xorInto(x, last)
	block.Encrypt(x, x)
	return x
}

func dbl(block []byte) []byte {
	out := make([]byte, 16)
	carry := block[0] >> 7
	for i := 0; i < 15; i++ {
		out[i] = block[i]<<1 | block[i+1]>>7
	}
	out[15] = block[15] << 1
	if carry == 1 {
		out[15] ^= 0x87
	}
	return out
}

func xorBytes(left, right []byte) []byte {
	out := make([]byte, len(left))
	for i := range left {
		if i < len(right) {
			out[i] = left[i] ^ right[i]
		} else {
			out[i] = left[i]
		}
	}
	return out
}

func xorInto(dst, src []byte) {
	for i := range dst {
		if i < len(src) {
			dst[i] ^= src[i]
		}
	}
}
