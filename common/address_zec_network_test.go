package common

import (
	"testing"

	"github.com/blang/semver"
)

// ZIP 316 Revision 2 UAs (zu…/tu…) must resolve to their own network from 1.136,
// so a testnet/regtest R2 address is never classified as the node's network.
func TestZECRev2GetNetwork(t *testing.T) {
	v135 := semver.MustParse("1.135.0")
	v136 := semver.MustParse("1.136.0")
	zuTest := Address("zutest1l9daudjtdvev9yk0q2kpwr0lhehskm72y64yszpng0dcn8x23za9p6ktsyxpqqefkwksmvapqyac9dum2anv9es4fwqswxg6drr3s33aezyff88kg0z6lqnrel245elupkrhkntr4pa55cy97uf95c3va8rhu5hs777w2c08dqu80lh5")

	cases := []struct {
		addr Address
		want ChainNetwork
	}{
		{zuTest, TestNet},
		{Address(zecRev2ZU), MockNet},
		{Address(zecRev2TU), MockNet},
	}
	for _, tc := range cases {
		if got := tc.addr.GetNetwork(v136, ZECChain); got != tc.want {
			t.Errorf("%s: GetNetwork(1.136) = %v, want %v", tc.addr, got, tc.want)
		}
		// 1.135 classification is unchanged: R2 UAs are unknown there and fall
		// through to the node's own network.
		if got := tc.addr.GetNetwork(v135, ZECChain); got != CurrentChainNetwork {
			t.Errorf("%s: GetNetwork(1.135) = %v, want %v", tc.addr, got, CurrentChainNetwork)
		}
	}
}
