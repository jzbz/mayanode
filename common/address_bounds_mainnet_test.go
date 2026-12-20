//go:build !testnet && !mocknet && !stagenet

package common

import (
	"testing"

	"github.com/blang/semver"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
)

func TestNewAddressLengthBoundAcceptsLongUnifiedAddress(t *testing.T) {
	transparent := "t1MMkDXvUzcVwdeMEEE1A874sijWrX3NoSJ"
	sapling := "u1xpa9hdpjkg0e9y9netn20chvuqtl9j7tdx7w5qp2wdcvrr809lqpul2wk53p7c5p900y8qlm4mzy63uu5g4k2w7fhk84jef4cc7fmjqn"
	orchard := "u1k399t95pnvkz46tz632mgfyr38ncs97h7g8cdp6e06ktzasqam7g7n96n3yw4ytva6gepkzjpnph7e8r658vvzqcadhw2lm5x57p0yw4"
	input, err := zec.BuildUnifiedAddressFromComponents(zec.UnifiedAddressComponents{
		Transparent: &transparent,
		Sapling:     &sapling,
		Orchard:     &orchard,
	}, zec.NetworkMain)
	if err != nil {
		t.Fatal(err)
	}
	if len(input) <= 200 {
		t.Fatalf("expected three-receiver address longer than 200 bytes, got %d", len(input))
	}
	addr, err := NewAddress(input, semver.MustParse("1.135.0"))
	if err != nil || addr.String() != input {
		t.Fatalf("long unified address rejected: %v", err)
	}
}
