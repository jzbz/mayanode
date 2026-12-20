package types

import (
	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type TypeObservedTxZECSaplingSuite struct{}

var _ = Suite(&TypeObservedTxZECSaplingSuite{})

// From 1.135.5 an outbound to a unified address also matches when it paid the
// transparent receiver, whatever the ZECSaplingOutputsDisabled mimir says; the
// Sapling receiver (the order before the switch) still matches. Below 1.135.5
// only the Sapling receiver matches, as before.
func (s TypeObservedTxZECSaplingSuite) TestTransparentReceiverMatches(c *C) {
	const (
		ua          = "uregtest177ng78krqe8mz8qhme9lj6jndp58m6z459ve4w08gekk5098y4yeskaghjgt9ruz6da60875z0hr4k8cftdszhqgxyzwmuse9rqn2f540rnch6ud93lzt5nqv74evamnry726exlyle7wfjwy3ucf4t0tz85vgrpv276sjh5lj7r79qjjd7a8fxrh3s2cpejj8l2m26mr3v7xdy2e04"
		transparent = "tmW8vdHND198SPheYfb3c8PAQSJsSLBNEP4"
		sapling     = "zregtestsapling1n8cv8ef3gq6avyvtpg9erspwewx5va374f6x0vr2hr6u3klrl9ammd3ldrmswxr7z5usud9cz4q"
		other       = "tmPqRmAf3fPtBBCbHigHbXCt4dP9B9LA5ua"
	)
	inHash := GetRandomTxHash()
	coin := common.NewCoin(common.ZECAsset, cosmos.NewUint(1000))
	memo := "OUT:" + inHash.String()
	action := TxOutItem{
		Chain:     common.ZECChain,
		ToAddress: common.Address(ua),
		Coin:      coin,
		Memo:      memo,
		InHash:    inHash,
	}
	for _, tc := range []struct {
		version string
		to      string
		match   bool
	}{
		{"1.135.4", sapling, true},
		{"1.135.4", transparent, false},
		{"1.135.5", sapling, true},
		{"1.135.5", transparent, true},
		{"1.135.5", other, false},
		{"1.136.0", sapling, true},
		{"1.136.0", transparent, true},
		{"1.136.0", other, false},
	} {
		comment := Commentf("%s %s", tc.version, tc.to[:12])
		v := semver.MustParse(tc.version)
		out := common.NewTx(GetRandomTxHash(), common.Address(other), common.Address(tc.to), common.Coins{coin}, nil, memo)
		out.Chain = common.ZECChain
		voter := NewObservedTxVoter(inHash, nil)
		voter.Actions = []TxOutItem{action}
		c.Check(voter.AddOutTxWithGasHeadroom(out, v, OutboundMaxGasMultipliers{Token: 3, Aggregator: 10}), Equals, tc.match, comment)
		c.Check(len(voter.OutTxs) == 1, Equals, tc.match, comment)
	}
}
