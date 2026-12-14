package bench

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"gitlab.okg.com/github/xlayer-sdk/pqc/go/mldsa"
	"gitlab.okg.com/github/xlayer-sdk/pqc/go/slhdsa"
)

func generate(t *testing.T, scheme string, count int) (string, pqVectorFile) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "vectors.json")
	if err := GeneratePQVectors(scheme, count, out); err != nil {
		t.Fatalf("GeneratePQVectors(%s, %d): %v", scheme, count, err)
	}
	bs, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var file pqVectorFile
	if err := json.Unmarshal(bs, &file); err != nil {
		t.Fatal(err)
	}
	return out, file
}

func TestGeneratePQVectorsProducesVerifiableVectorsOfPrecompileSize(t *testing.T) {
	verifiers := map[string]func(pk, digest, sig []byte) bool{
		SchemeMLDSA: func(pk, digest, sig []byte) bool {
			ok, err := mldsa.Verify(pk, digest, sig)
			return err == nil && ok
		},
		SchemeSLHDSA: func(pk, digest, sig []byte) bool {
			ok, err := slhdsa.Verify(pk, digest, sig)
			return err == nil && ok
		},
	}
	for scheme, verify := range verifiers {
		t.Run(scheme, func(t *testing.T) {
			_, file := generate(t, scheme, 3)
			if file.Scheme != scheme || len(file.Vectors) != 3 {
				t.Fatalf("got scheme %q with %d vectors", file.Scheme, len(file.Vectors))
			}
			sizes := pqSchemeSizes[scheme]
			seen := map[string]bool{}
			for i, raw := range file.Vectors {
				pk, _ := decodeHex(raw.PK)
				digest, _ := decodeHex(raw.Digest)
				sig, _ := decodeHex(raw.Sig)
				if len(pk) != sizes.pk || len(sig) != sizes.sig || len(digest) != 32 {
					t.Fatalf("vector %d has sizes pk=%d sig=%d digest=%d", i, len(pk), len(sig), len(digest))
				}
				if !verify(pk, digest, sig) {
					t.Errorf("vector %d does not verify", i)
				}
				if seen[raw.PK] {
					t.Errorf("vector %d reuses a public key", i)
				}
				seen[raw.PK] = true
			}
		})
	}
}

func TestGeneratePQVectorsPublicKeysAreReproducible(t *testing.T) {
	for _, scheme := range []string{SchemeMLDSA, SchemeSLHDSA} {
		_, first := generate(t, scheme, 2)
		_, second := generate(t, scheme, 2)
		for i := range first.Vectors {
			if first.Vectors[i].PK != second.Vectors[i].PK || first.Vectors[i].Digest != second.Vectors[i].Digest {
				t.Errorf("%s vector %d differs between runs", scheme, i)
			}
		}
	}
}

func TestGeneratePQVectorsSLHDSAMatchesXLayerRustToolKeys(t *testing.T) {
	// Vector 0 uses seed bytes b=0: SK.seed=[0;16], SK.prf=[0x55;16], PK.seed=[0xaa;16].
	want := bytes.Join([][]byte{bytes.Repeat([]byte{0}, 16), bytes.Repeat([]byte{0x55}, 16), bytes.Repeat([]byte{0xaa}, 16)}, nil)
	if !bytes.Equal(slhdsaSeed(0), want) {
		t.Fatalf("slhdsaSeed(0) = %x, want %x", slhdsaSeed(0), want)
	}
}

func TestSignPQVectorsIsRepeatableAndMatchesPrecompileSizes(t *testing.T) {
	for _, scheme := range []string{SchemeMLDSA, SchemeSLHDSA} {
		first, err := SignPQVectors(scheme, 3)
		if err != nil {
			t.Fatal(err)
		}
		second, err := SignPQVectors(scheme, 3)
		if err != nil {
			t.Fatal(err)
		}
		sizes := pqSchemeSizes[scheme]
		for i := range first {
			v := first[i]
			if len(v.pk) != sizes.pk || len(v.sig) != sizes.sig || len(v.digest) != 32 {
				t.Errorf("%s vector %d has sizes pk=%d sig=%d digest=%d", scheme, i, len(v.pk), len(v.sig), len(v.digest))
			}
			// precompile-init registers these keys and precompile-bench signs again, so the two
			// runs must agree exactly.
			if !bytes.Equal(v.pk, second[i].pk) || !bytes.Equal(v.sig, second[i].sig) || !bytes.Equal(v.digest, second[i].digest) {
				t.Errorf("%s vector %d differs between runs", scheme, i)
			}
		}
	}
}

func TestSignPQVectorsRejectsBadCounts(t *testing.T) {
	for name, call := range map[string]func() error{
		"zero":             func() error { _, err := SignPQVectors(SchemeMLDSA, 0); return err },
		"negative":         func() error { _, err := SignPQVectors(SchemeSLHDSA, -1); return err },
		"too many slh-dsa": func() error { _, err := SignPQVectors(SchemeSLHDSA, maxSLHDSAVectors+1); return err },
		"unknown scheme":   func() error { _, err := SignPQVectors("rsa", 1); return err },
	} {
		if err := call(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestGeneratePQVectorsExportsTheSameVectorsAsSignPQVectors(t *testing.T) {
	_, file := generate(t, SchemeSLHDSA, 2)
	signed, err := SignPQVectors(SchemeSLHDSA, 2)
	if err != nil {
		t.Fatal(err)
	}
	for i, raw := range file.Vectors {
		pk, _ := decodeHex(raw.PK)
		sig, _ := decodeHex(raw.Sig)
		if !bytes.Equal(pk, signed[i].pk) || !bytes.Equal(sig, signed[i].sig) {
			t.Errorf("exported vector %d differs from the in-process one", i)
		}
	}
}
func TestGeneratePQVectorsRejectsBadInput(t *testing.T) {
	out := filepath.Join(t.TempDir(), "v.json")
	for name, call := range map[string]func() error{
		"unknown scheme":        func() error { return GeneratePQVectors("rsa", 1, out) },
		"zero count":            func() error { return GeneratePQVectors(SchemeMLDSA, 0, out) },
		"negative count":        func() error { return GeneratePQVectors(SchemeMLDSA, -1, out) },
		"too many slh-dsa keys": func() error { return GeneratePQVectors(SchemeSLHDSA, maxSLHDSAVectors+1, out) },
	} {
		if err := call(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a rejected call still wrote an output file")
	}
}

func TestGeneratePQVectorsMLDSASeedMatchesXLayerRustTool(t *testing.T) {
	// Vector i seeds ML-DSA key generation with index(8 bytes, big endian) || 24 zero bytes.
	want := make([]byte, 32)
	want[7] = 5
	if !bytes.Equal(mldsaSeed(5), want) {
		t.Fatalf("mldsaSeed(5) = %x, want %x", mldsaSeed(5), want)
	}
}
