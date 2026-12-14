package bench

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"

	"gitlab.okg.com/github/xlayer-sdk/pqc/go/mldsa"
	"gitlab.okg.com/github/xlayer-sdk/pqc/go/slhdsa"
)

// Signed test vectors for the precompile bench, produced with the xlayer-sdk Go PQC SDK (vendored as
// the third_party/xlayer-sdk submodule, module gitlab.okg.com/github/xlayer-sdk/pqc/go). Keys are derived from the vector index, so the output is
// reproducible. The vectors hold only public data: public key, digest and signature.

// maxSLHDSAVectors is the number of distinct keys: they are derived from one seed byte, the same
// scheme the Rust cross-check tool (crates/xlayer-pq-vectors) uses.
const maxSLHDSAVectors = 256

// pqDigest is the 32-byte message signed by vector i: index(8B, big endian) ++ "xlayerPQ" ++ zeros.
func pqDigest(i int) []byte {
	d := make([]byte, 32)
	binary.BigEndian.PutUint64(d, uint64(i))
	copy(d[8:], "xlayerPQ")
	return d
}

// mldsaSeed matches the Rust tool: index (8 bytes, big endian) followed by 24 zero bytes.
// These are public, deliberately insecure test seeds; never use them for real keys.
func mldsaSeed(i int) []byte {
	seed := make([]byte, mldsa.SeedLen)
	binary.BigEndian.PutUint64(seed, uint64(i))
	return seed
}

func mldsaVector(i int) (pqVector, error) {
	key, err := mldsa.KeyFromSeed(mldsaSeed(i))
	if err != nil {
		return pqVector{}, err
	}
	digest := pqDigest(i)
	sig, err := key.SignDeterministic(digest)
	if err != nil {
		return pqVector{}, err
	}
	pk := key.PublicKey()
	if ok, err := mldsa.Verify(pk, digest, sig); err != nil || !ok {
		return pqVector{}, fmt.Errorf("vector %d failed self-verification (%v)", i, err)
	}
	return pqVector{pk: pk, digest: digest, sig: sig}, nil
}

// slhdsaSeed matches the Rust tool: SK.seed=[b;16], SK.prf=[b^0x55;16], PK.seed=[b^0xaa;16].
func slhdsaSeed(i int) []byte {
	b := byte(i)
	return bytes.Join([][]byte{
		bytes.Repeat([]byte{b}, 16),
		bytes.Repeat([]byte{b ^ 0x55}, 16),
		bytes.Repeat([]byte{b ^ 0xaa}, 16),
	}, nil)
}

func slhdsaVector(i int) (pqVector, error) {
	key, err := slhdsa.KeyFromSeed(slhdsaSeed(i))
	if err != nil {
		return pqVector{}, err
	}
	digest := pqDigest(i)
	sig, err := key.SignDeterministic(digest)
	if err != nil {
		return pqVector{}, err
	}
	pk := key.PublicKey()
	if ok, err := slhdsa.Verify(pk, digest, sig); err != nil || !ok {
		return pqVector{}, fmt.Errorf("vector %d failed self-verification (%v)", i, err)
	}
	return pqVector{pk: pk, digest: digest, sig: sig}, nil
}

func encodeVector(pk, digest, sig []byte) pqVectorJSON {
	return pqVectorJSON{
		PK:     "0x" + hex.EncodeToString(pk),
		Digest: "0x" + hex.EncodeToString(digest),
		Sig:    "0x" + hex.EncodeToString(sig),
	}
}

// SignPQVectors signs `count` vectors for the scheme in-process with the xlayer-sdk Go SDK. Keys
// and (deterministic) signatures depend only on the index, so precompile-init and precompile-bench
// get identical vectors. Every vector is verified before it is returned.
func SignPQVectors(scheme string, count int) ([]pqVector, error) {
	if count <= 0 {
		return nil, fmt.Errorf("number of keys must be positive, got %d", count)
	}
	sign := mldsaVector
	switch scheme {
	case SchemeMLDSA:
	case SchemeSLHDSA:
		if count > maxSLHDSAVectors {
			return nil, fmt.Errorf("slh-dsa supports at most %d keys, got %d", maxSLHDSAVectors, count)
		}
		sign = slhdsaVector
	default:
		return nil, fmt.Errorf("unknown scheme %q", scheme)
	}
	vectors := make([]pqVector, count)
	for i := range vectors {
		var err error
		if vectors[i], err = sign(i); err != nil {
			return nil, err
		}
	}
	return vectors, nil
}

// GeneratePQVectors exports `count` signed vectors for the scheme as JSON to out (default
// testdata/pq-vectors-<scheme>.json), e.g. for the Rust cross-check (`make pq-verify`).
func GeneratePQVectors(schemeFlag string, count int, out string) error {
	scheme, err := resolveScheme(schemeFlag)
	if err != nil {
		return err
	}
	vectors, err := SignPQVectors(scheme, count)
	if err != nil {
		return err
	}
	if out == "" {
		out = fmt.Sprintf(pqVectorsPattern, scheme)
	}
	file := pqVectorFile{Scheme: scheme, Vectors: make([]pqVectorJSON, count)}
	for i, v := range vectors {
		file.Vectors[i] = encodeVector(v.pk, v.digest, v.sig)
	}
	bs, err := json.Marshal(file)
	if err != nil {
		return err
	}
	if err := os.WriteFile(out, bs, 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote %d %s vectors to %s\n", count, scheme, out)
	return nil
}
