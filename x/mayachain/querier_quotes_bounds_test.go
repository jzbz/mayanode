package mayachain

import (
	"net/url"
	"strings"
	"testing"

	"github.com/blang/semver"
	abci "github.com/tendermint/tendermint/abci/types"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

func TestQuoteNumericLengthBoundBeforeParsing(t *testing.T) {
	for _, name := range []string{amountParam, toleranceBasisPointsParam, liquidityToleranceBpsParam} {
		for _, size := range []int{quoteMaxUintLength + 1} {
			params := url.Values{fromAssetParam: {"BTC.BTC"}, toAssetParam: {"ETH.ETH"}, amountParam: {"1"}}
			params.Set(name, strings.Repeat("9", size))
			// A nil manager proves rejection before any version, asset or address
			// processing, including the arbitrary-precision Uint parser.
			res, err := queryQuoteSwap(cosmos.Context{}, abci.RequestQuery{Data: []byte("/quote/swap?" + params.Encode())}, nil)
			if err != nil || !strings.Contains(string(res), name+" exceeds maximum numeric length") {
				t.Fatalf("expected early %s rejection at %d bytes: %s, %v", name, size, res, err)
			}
		}
	}
	_, err := quoteParseParams([]byte("/quote/swap?amount=" + strings.Repeat("9", 1_000_000)))
	if err == nil || !strings.Contains(err.Error(), "quote request exceeds maximum length") {
		t.Fatalf("expected raw request bound before parsing, got %v", err)
	}

	validAtLimit := []byte("/quote/swap?x=" + strings.Repeat("a", quoteMaxRequestLength-len("/quote/swap?x=")))
	if len(validAtLimit) != quoteMaxRequestLength {
		t.Fatalf("invalid test fixture length: %d", len(validAtLimit))
	}
	if _, err := quoteParseParams(validAtLimit); err != nil {
		t.Fatalf("request exactly at %d bytes rejected: %v", quoteMaxRequestLength, err)
	}
	if _, err := quoteParseParams(append(validAtLimit, 'a')); err == nil {
		t.Fatalf("request above %d bytes accepted", quoteMaxRequestLength)
	}
}

func TestQuoteDecimalUintBounds(t *testing.T) {
	const maxUint = "115792089237316195423570985008687907853269984665640564039457584007913129639935"
	const overflow = "115792089237316195423570985008687907853269984665640564039457584007913129639936"
	for _, tc := range []struct{ input, want string }{
		{strings.Repeat("0", quoteMaxUintLength), "0"},
		{"00089", "89"},
		{"18446744073709551616", "18446744073709551616"},
		{maxUint, maxUint},
	} {
		params, err := quoteParseParams([]byte("/quote/swap?amount=" + url.QueryEscape(tc.input)))
		if err != nil {
			t.Fatalf("bounded decimal input %q rejected: %v", tc.input, err)
		}
		got, err := cosmos.ParseDecimalUint(params.Get(amountParam))
		if err != nil {
			t.Fatalf("parsing %q: %v", tc.input, err)
		}
		if got.String() != tc.want {
			t.Errorf("parsing %q: got %s, want %s", tc.input, got, tc.want)
		}
	}
	for _, input := range []string{"", "-1", "+1", "0o10", "0x" + strings.Repeat("f", 64), "0b10", "1_0", overflow} {
		if _, err := cosmos.ParseDecimalUint(input); err == nil {
			t.Errorf("accepted invalid decimal amount %q", input)
		}
	}
	_, err := quoteParseParams([]byte("/quote/swap?amount=1&amount=" + strings.Repeat("9", quoteMaxUintLength+1)))
	if err == nil {
		t.Fatal("oversized repeated numeric parameter accepted")
	}
	_, err = quoteParseParams([]byte("/quote/swap?affiliate_bps=1/" + strings.Repeat("9", quoteMaxUintLength+1)))
	if err == nil {
		t.Fatal("oversized affiliate numeric value accepted")
	}
	if _, err = quoteParseParams([]byte("/quote/swap?affiliate_bps=" + strings.Repeat("0", quoteMaxUintLength))); err != nil {
		t.Fatalf("affiliate BPS exactly at numeric limit rejected: %v", err)
	}
}

type QueryInputBoundsSuite struct{}

var _ = Suite(&QueryInputBoundsSuite{})

func (s *QueryInputBoundsSuite) TestAddressQueriesBoundedBeforeUpgrade(c *C) {
	validAddress := "1BoatSLRHtKNngkdXEeobR76b53LETtpyT"
	for _, version := range []string{"1.133.0", "1.134.0"} {
		ctx, mgr := setupManagerForTestVersion(c, semver.MustParse(version))
		for _, size := range []int{common.MaxAddressLength + 1, 1_000_000} {
			address := strings.Repeat("1", size)
			_, err := queryLiquidityProvider(ctx, []string{"BTC.BTC", address}, abci.RequestQuery{}, mgr)
			c.Assert(err, ErrorMatches, "address exceeds maximum length of 512 bytes")
			_, err = querySwapperClout(ctx, []string{address}, mgr)
			c.Assert(err, ErrorMatches, "address exceeds maximum length of 512 bytes")
			_, err = queryLiquidityAuctionTier(ctx, []string{"BTC.BTC", address}, abci.RequestQuery{}, mgr)
			c.Assert(err, ErrorMatches, "address exceeds maximum length of 512 bytes")
		}
		// A supported address proceeds past decoding on each pre-upgrade version;
		// this query may succeed when the address has no liquidity-provider record.
		_, err := queryLiquidityProvider(ctx, []string{"BTC.BTC", validAddress}, abci.RequestQuery{}, mgr)
		c.Assert(err, IsNil)
		_, err = querySwapperClout(ctx, []string{validAddress}, mgr)
		c.Assert(err, IsNil)
		_, err = queryLiquidityAuctionTier(ctx, []string{"BTC.BTC", validAddress}, abci.RequestQuery{}, mgr)
		c.Assert(err, IsNil)
	}
}

func (s *QueryInputBoundsSuite) TestQuoteAddressBoundaryAndSupportedAddresses(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.134.0"))
	_, err := quoteParseAddress(ctx, mgr, strings.Repeat("1", common.MaxAddressLength), common.BTCChain)
	c.Assert(err, NotNil) // Invalid address reaches regular address/name validation.
	c.Assert(strings.Contains(err.Error(), "maximum length"), Equals, false)
	for _, tc := range []struct {
		address string
		chain   common.Chain
	}{
		{"1BoatSLRHtKNngkdXEeobR76b53LETtpyT", common.BTCChain},
		{"0x0000000000000000000000000000000000000001", common.ETHChain},
		{"addr1vx2fxv2umyhttkxyxp8x0dlpdt3k6cwng5pxj3jhsydzers66hrl8", common.ADAChain},
	} {
		address, err := quoteParseAddress(ctx, mgr, tc.address, tc.chain)
		c.Assert(err, IsNil)
		c.Assert(address.String(), Equals, tc.address)
	}
}

func TestQuoteAddressLengthBoundBeforeLookup(t *testing.T) {
	// A nil manager proves no decoder version or MAYAName lookup is reached.
	for _, size := range []int{common.MaxAddressLength + 1, 1_000_000} {
		addr, err := quoteParseAddress(cosmos.Context{}, nil, strings.Repeat("1", size), common.BTCChain)
		if addr != common.NoAddress || err == nil || !strings.Contains(err.Error(), "maximum length") {
			t.Fatalf("expected early length rejection for %d bytes: %q, %v", size, addr, err)
		}
	}
}

func TestQuoteAffiliateLengthBoundBeforeParsing(t *testing.T) {
	for _, tc := range []struct {
		names []string
		bps   []string
	}{
		{names: []string{strings.Repeat("a", 1_000_000)}},
		{names: []string{strings.Repeat("/", 1_000_000)}},
		{bps: []string{strings.Repeat("9", 1_000_000)}},
		{names: make([]string, constants.MaxMayaMemoSize+2)},
		{bps: make([]string, constants.MaxMayaMemoSize+2)},
		{names: []string{strings.Repeat("a", 256), strings.Repeat("b", 256)}},
	} {
		_, _, _, total, err := parseMultipleAffiliateParams(cosmos.Context{}, nil, tc.names, tc.bps)
		if err == nil || !strings.Contains(err.Error(), "maximum length") || !total.IsZero() {
			t.Fatalf("expected rejection before split/Uint/lookup: %v, %s", err, total)
		}
	}
}

func TestQuoteAffiliateLengthBoundary(t *testing.T) {
	for _, params := range [][]string{nil, {""}, {"alice/bob", "carol"}, {"10/20", "30"}, {strings.Repeat("a", constants.MaxMayaMemoSize)}, {strings.Repeat("a", 255), strings.Repeat("b", 256)}} {
		if err := quoteValidateAffiliateParams(params); err != nil {
			t.Fatalf("bounded affiliate parameters rejected: %v", err)
		}
	}
}
