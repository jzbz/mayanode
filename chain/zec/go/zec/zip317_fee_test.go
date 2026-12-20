package zec

import (
	"fmt"
	"strings"
	"testing"

	. "gopkg.in/check.v1"
)

func opReturnSizeForMemo(memo string) uint64 {
	return zip317OpReturnOutputSize(len(memo))
}

func Test(t *testing.T) { TestingT(t) }

type Zip317FeeSuite struct{}

var _ = Suite(&Zip317FeeSuite{})

func (s *Zip317FeeSuite) TestZip317OpReturnOutputSizeBoundaries(c *C) {
	cases := []struct {
		memoLen int
		want    uint64
	}{
		{memoLen: 0, want: 0},
		{memoLen: 75, want: 86},
		{memoLen: 76, want: 88},
		{memoLen: 255, want: 269},
		{memoLen: 256, want: 271},
		{memoLen: 65535, want: 65552},
		{memoLen: 65536, want: 65555},
	}

	for _, tc := range cases {
		c.Assert(zip317OpReturnOutputSize(tc.memoLen), Equals, tc.want)
	}
}

func (s *Zip317FeeSuite) TestZip317FeeGoMatchesRust(c *C) {
	c.Assert(InitZec(), IsNil)

	memo75 := strings.Repeat("a", 75)
	memo120 := strings.Repeat("b", 120)
	memo10 := strings.Repeat("c", 10)

	cases := []struct {
		name                string
		inCount             uint64
		toAddress           string
		memo                string
		includeChange       bool
		height              uint32
		network             Network
		wantTransparentOuts uint64
		wantOpReturnSize    uint64
		wantSaplingOutputs  uint64
		wantOrchardActions  uint64
	}{
		{
			name:                "transparent_no_memo_no_change",
			inCount:             1,
			toAddress:           "tmNUFAr71YAW3eXetm8fhx7k8zpUJYQiKZP",
			memo:                "",
			includeChange:       false,
			height:              211,
			network:             NetworkRegtest,
			wantTransparentOuts: 1,
			wantOpReturnSize:    0,
		},
		{
			name:                "transparent_with_change_memo_75",
			inCount:             2,
			toAddress:           "tmNUFAr71YAW3eXetm8fhx7k8zpUJYQiKZP",
			memo:                memo75,
			includeChange:       true,
			height:              211,
			network:             NetworkRegtest,
			wantTransparentOuts: 2,
			wantOpReturnSize:    opReturnSizeForMemo(memo75),
		},
		{
			name:                "transparent_large_memo_no_change",
			inCount:             1,
			toAddress:           "tmNUFAr71YAW3eXetm8fhx7k8zpUJYQiKZP",
			memo:                memo120,
			includeChange:       false,
			height:              211,
			network:             NetworkRegtest,
			wantTransparentOuts: 1,
			wantOpReturnSize:    opReturnSizeForMemo(memo120),
		},
		{
			name:                "tex_with_change_small_memo",
			inCount:             3,
			toAddress:           "texregtest1syxf0pmzxlp0s6dx43fdtw5t67cmdzun9290lw",
			memo:                memo10,
			includeChange:       true,
			height:              211,
			network:             NetworkRegtest,
			wantTransparentOuts: 2,
			wantOpReturnSize:    opReturnSizeForMemo(memo10),
		},
		{
			name:                "sapling_with_change",
			inCount:             2,
			toAddress:           "zregtestsapling1d4fhd70put273u8twwzdck75lfraxa7jj2cn2jnmkuz3aczduda7vnv7p3wr2w05y0qux0w4tva",
			memo:                "",
			includeChange:       true,
			height:              211,
			network:             NetworkRegtest,
			wantTransparentOuts: 1,
			wantSaplingOutputs:  2,
		},
		{
			name:               "sapling_no_change",
			inCount:            1,
			toAddress:          "zregtestsapling1d4fhd70put273u8twwzdck75lfraxa7jj2cn2jnmkuz3aczduda7vnv7p3wr2w05y0qux0w4tva",
			memo:               "",
			includeChange:      false,
			height:             211,
			network:            NetworkRegtest,
			wantSaplingOutputs: 2,
		},
		{
			// UA with a Sapling receiver: NU6.3 normalization is Sapling-first,
			// so the outbound (and its fee) is a Sapling output, not Orchard.
			name:               "unified_sapling_first_no_change",
			inCount:            1,
			toAddress:          "uregtest12yrte58vya7tukxkurmhdkw8xht7askqlk0h94kz4mlwx5f0up0wet88larrg9qx0t92dqtkvpxxmavuxyqahhu6n3yjtwdug05g5ntwz7lv00pr35kfs5yu0ggp57f6pvm0y5k0lsqzjunxyvzgkg0yf6kh2xpk5hdxrclymsdl4kmt",
			memo:               "",
			includeChange:      false,
			height:             211,
			network:            NetworkRegtest,
			wantSaplingOutputs: 2,
		},
		{
			name:                "unified_sapling_first_with_change",
			inCount:             1,
			toAddress:           "uregtest12yrte58vya7tukxkurmhdkw8xht7askqlk0h94kz4mlwx5f0up0wet88larrg9qx0t92dqtkvpxxmavuxyqahhu6n3yjtwdug05g5ntwz7lv00pr35kfs5yu0ggp57f6pvm0y5k0lsqzjunxyvzgkg0yf6kh2xpk5hdxrclymsdl4kmt",
			memo:                "",
			includeChange:       true,
			height:              211,
			network:             NetworkRegtest,
			wantTransparentOuts: 1,
			wantSaplingOutputs:  2,
		},
		{
			// Orchard-only UA (no Sapling/transparent receiver): still normalizes
			// to Orchard pre-v1.131, so the fee counts Orchard actions.
			name:               "unified_orchard_only_no_change",
			inCount:            1,
			toAddress:          "uregtest1ms0jtdhsyhmw4x0askw25skdwppmch2tsrxc8qdjphdxcyaa3af44436c5venzdvsh2myc9rczd96ud4h9v8a5muhsl4h7fqycp5zt9l",
			memo:               "",
			includeChange:      false,
			height:             211,
			network:            NetworkRegtest,
			wantOrchardActions: 2,
		},
		{
			name:                "unified_orchard_only_with_change",
			inCount:             1,
			toAddress:           "uregtest1ms0jtdhsyhmw4x0askw25skdwppmch2tsrxc8qdjphdxcyaa3af44436c5venzdvsh2myc9rczd96ud4h9v8a5muhsl4h7fqycp5zt9l",
			memo:                "",
			includeChange:       true,
			height:              211,
			network:             NetworkRegtest,
			wantTransparentOuts: 1,
			wantOrchardActions:  2,
		},
	}

	for _, tc := range cases {
		gotTransparent, gotOpReturn, gotSapling, gotOrchard, err := zip317OutboundComponents(tc.toAddress, tc.memo, tc.includeChange, tc.network)
		if err != nil {
			fmt.Printf("[zip317] FAIL case=%s err=%v\n", tc.name, err)
			c.Fatalf("%s: zip317OutboundComponents error: %v", tc.name, err)
		}

		goFee, err := CalculateZip317Fee(tc.inCount, tc.toAddress, tc.memo, tc.includeChange, tc.height, tc.network)
		if err != nil {
			fmt.Printf("[zip317] FAIL case=%s err=%v\n", tc.name, err)
			c.Fatalf("%s: CalculateZip317Fee error: %v", tc.name, err)
		}

		rustFee, err := Zip317Fee(
			tc.height,
			tc.inCount,
			gotTransparent,
			gotOpReturn,
			gotSapling,
			gotOrchard,
			tc.network,
		)
		if err != nil {
			fmt.Printf("[zip317] FAIL case=%s err=%v\n", tc.name, err)
			c.Fatalf("%s: Zip317Fee error: %v", tc.name, err)
		}

		mismatches := make([]string, 0, 5)
		if gotTransparent != tc.wantTransparentOuts {
			mismatches = append(mismatches, fmt.Sprintf("transparent %d!=%d", gotTransparent, tc.wantTransparentOuts))
		}
		if gotOpReturn != tc.wantOpReturnSize {
			mismatches = append(mismatches, fmt.Sprintf("op_return %d!=%d", gotOpReturn, tc.wantOpReturnSize))
		}
		if gotSapling != tc.wantSaplingOutputs {
			mismatches = append(mismatches, fmt.Sprintf("sapling %d!=%d", gotSapling, tc.wantSaplingOutputs))
		}
		if gotOrchard != tc.wantOrchardActions {
			mismatches = append(mismatches, fmt.Sprintf("orchard %d!=%d", gotOrchard, tc.wantOrchardActions))
		}
		if goFee != rustFee {
			mismatches = append(mismatches, fmt.Sprintf("fee %d!=%d", goFee, rustFee))
		}

		status := "OK"
		if len(mismatches) > 0 {
			status = "FAIL"
		}
		fmt.Printf("[zip317] %s case=%s in=%d tOut=%d opret=%d sapling=%d orchard=%d goFee=%d rustFee=%d",
			status, tc.name, tc.inCount, gotTransparent, gotOpReturn, gotSapling, gotOrchard, goFee, rustFee,
		)
		if len(mismatches) > 0 {
			fmt.Printf(" mismatches=%s", strings.Join(mismatches, "; "))
		}
		fmt.Printf("\n")

		c.Assert(gotTransparent, Equals, tc.wantTransparentOuts, Commentf(tc.name))
		c.Assert(gotOpReturn, Equals, tc.wantOpReturnSize, Commentf(tc.name))
		c.Assert(gotSapling, Equals, tc.wantSaplingOutputs, Commentf(tc.name))
		c.Assert(gotOrchard, Equals, tc.wantOrchardActions, Commentf(tc.name))
		c.Assert(goFee, Equals, rustFee, Commentf(tc.name))

		reducedRustFee, err := Zip2009Fee(
			tc.height, tc.inCount, gotTransparent, gotOpReturn, gotSapling, gotOrchard, tc.network,
		)
		c.Assert(err, IsNil, Commentf(tc.name))
		reducedFee, err := Zip317Revision2.CalculateOutboundFee(
			tc.inCount, tc.toAddress, tc.memo, tc.includeChange, tc.height, tc.network,
		)
		c.Assert(err, IsNil, Commentf(tc.name))
		c.Assert(reducedRustFee, Equals, rustFee/5, Commentf(tc.name))
		c.Assert(reducedFee, Equals, reducedRustFee, Commentf(tc.name))
	}
}

func (s *Zip317FeeSuite) TestZip2009MinimumFee(c *C) {
	fee, err := Zip2009Fee(211, 1, 1, 0, 0, 0, NetworkRegtest)
	c.Assert(err, IsNil)
	c.Assert(fee, Equals, uint64(2_000))
}
