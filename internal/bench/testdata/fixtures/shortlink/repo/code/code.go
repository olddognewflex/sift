// Package code generates and checks short codes.
package code

import (
	"crypto/rand"
	"math/big"
	"strings"
)

// Length is the number of characters in a code.
const Length = 7

const alphabet = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

// New returns a random code of Length characters from the alphabet.
func New() (string, error) {
	b := make([]byte, Length)
	n := big.NewInt(int64(len(alphabet)))
	for i := range b {
		k, err := rand.Int(rand.Reader, n)
		if err != nil {
			return "", err
		}
		b[i] = alphabet[k.Int64()]
	}
	return string(b), nil
}

// Valid reports whether s has the form of a code New returns.
func Valid(s string) bool {
	if len(s) != Length {
		return false
	}
	for i := 0; i < len(s); i++ {
		if strings.IndexByte(alphabet, s[i]) < 0 {
			return false
		}
	}
	return true
}
