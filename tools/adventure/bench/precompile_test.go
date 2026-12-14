package bench

import (
	"bytes"
	"encoding/hex"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

func fakeVector(scheme string) pqVector {
	s := pqSchemeSizes[scheme]
	return pqVector{
		pk:     bytes.Repeat([]byte{0xa1}, s.pk),
		digest: bytes.Repeat([]byte{0xd1}, 32),
		sig:    bytes.Repeat([]byte{0x51}, s.sig),
	}
}

// The two precompiles take their fields in different orders; getting this wrong makes every
// verification fail silently (the precompile just returns 0).
func TestPrecompileInputLayout(t *testing.T) {
	v := fakeVector(SchemeMLDSA)
	in := precompileInput(SchemeMLDSA, v)
	if len(in) != 1952+3309+32 {
		t.Fatalf("ml-dsa input len = %d", len(in))
	}
	if !bytes.Equal(in[:1952], v.pk) || !bytes.Equal(in[1952:1952+3309], v.sig) || !bytes.Equal(in[1952+3309:], v.digest) {
		t.Fatal("ml-dsa layout must be pk ++ sig ++ msg")
	}

	v = fakeVector(SchemeSLHDSA)
	in = precompileInput(SchemeSLHDSA, v)
	if len(in) != 32+32+7856 {
		t.Fatalf("slh-dsa input len = %d", len(in))
	}
	if !bytes.Equal(in[:32], v.pk) || !bytes.Equal(in[32:64], v.digest) || !bytes.Equal(in[64:], v.sig) {
		t.Fatal("slh-dsa layout must be pk ++ msg ++ sig")
	}
}

func TestTamperChangesOnlySignature(t *testing.T) {
	v := fakeVector(SchemeSLHDSA)
	bad := tamper(v)
	if bytes.Equal(bad.sig, v.sig) {
		t.Fatal("signature unchanged")
	}
	if !bytes.Equal(bad.pk, v.pk) || !bytes.Equal(bad.digest, v.digest) || len(bad.sig) != len(v.sig) {
		t.Fatal("tamper must only flip signature bytes")
	}
	if v.sig[len(v.sig)/2] != 0x51 {
		t.Fatal("tamper mutated the original")
	}
}

func TestResolveScheme(t *testing.T) {
	for _, ok := range []string{SchemeMLDSA, SchemeSLHDSA} {
		if got, err := resolveScheme(ok); err != nil || got != ok {
			t.Fatalf("resolveScheme(%q) = %q, %v", ok, got, err)
		}
	}
	if _, err := resolveScheme("dilithium"); err == nil {
		t.Fatal("unknown scheme accepted")
	}
	if _, err := resolveScheme(""); err == nil {
		t.Fatal("empty scheme with empty config accepted")
	}
}

func TestPQAccountABIPacks(t *testing.T) {
	pqABI, err := abi.JSON(strings.NewReader(PQAccountABI))
	if err != nil {
		t.Fatal(err)
	}
	for _, scheme := range []string{SchemeMLDSA, SchemeSLHDSA} {
		data, err := packExecute(pqABI, scheme, 3, fakeVector(scheme))
		if err != nil {
			t.Fatalf("%s: %v", scheme, err)
		}
		if want := pqABI.Methods[executeMethod(scheme)].ID; !bytes.Equal(data[:4], want) {
			t.Fatalf("%s: wrong selector", scheme)
		}
	}
	if _, err := pqABI.Pack("register", big.NewInt(0), []byte{1}); err != nil {
		t.Fatal(err)
	}
	if _, err := hex.DecodeString(PQAccountByteCodeBinHex); err != nil {
		t.Fatalf("bytecode is not hex: %v", err)
	}
}
