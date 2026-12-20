package zcash

import (
	"testing"

	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
)

func TestMaxGasForTransparentAndShieldedDestinations(t *testing.T) {
	for _, test := range []struct {
		name   string
		inputs uint64
		rule   zec.Zip317FeeRule
		want   uint64
	}{
		{"original transparent maximum", 1, zec.Zip317Original, 25_000},
		{"original shielded maximum", 10, zec.Zip317Original, 60_000},
		{"ZIP 2009 transparent maximum", 1, zec.Zip317Revision2, 5_000},
		{"ZIP 2009 shielded maximum", 10, zec.Zip317Revision2, 12_000},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := getMaxGasForInputs(test.inputs, test.rule)
			if err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Fatalf("estimate = %d, want %d", got, test.want)
			}
		})
	}
}

func TestZip2009Activation(t *testing.T) {
	legacy := semver.MustParse("1.135.4")
	active := semver.MustParse("1.136.0")
	for _, test := range []struct {
		name    string
		version semver.Version
		network zec.Network
		height  int64
		want    zec.Zip317FeeRule
	}{
		{"mainnet old MAYA version", legacy, zec.NetworkMain, 3_590_000, zec.Zip317Original},
		{"mainnet before ZEC activation", active, zec.NetworkMain, 3_589_999, zec.Zip317Original},
		{"mainnet at ZEC activation", active, zec.NetworkMain, 3_590_000, zec.Zip317Revision2},
		{"testnet before ZEC activation", active, zec.NetworkTest, 4_465_025, zec.Zip317Original},
		{"testnet at ZEC activation", active, zec.NetworkTest, 4_465_026, zec.Zip317Revision2},
		{"regtest old MAYA version", legacy, zec.NetworkRegtest, 100, zec.Zip317Original},
		{"regtest active MAYA version", active, zec.NetworkRegtest, 100, zec.Zip317Revision2},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := zip317FeeRule(test.version, test.network, test.height); got != test.want {
				t.Fatalf("ZIP 317 fee rule = %v, want %v", got, test.want)
			}
		})
	}
}
