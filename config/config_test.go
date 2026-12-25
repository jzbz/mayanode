package config

import (
	"bytes"
	"math"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/viper"
	. "gopkg.in/check.v1"
	"gopkg.in/yaml.v2"

	"gitlab.com/mayachain/mayanode/common"
)

func TestPackage(t *testing.T) { TestingT(t) }

type Test struct{}

var _ = Suite(&Test{})

func (Test) TestAllDefaultDefined(c *C) {
	// In order to override configuration values, defaults must first be defined
	// in the default YAML file. This test ensures all fields have defaults defined.

	confMap := map[interface{}]interface{}{}
	err := yaml.Unmarshal(defaultConfig, &confMap)
	c.Assert(err, IsNil)

	// recursive check defaults for all fields in config struct
	check(c, []string{}, confMap, reflect.TypeOf(Config{}))
}

func check(c *C, path []string, cm map[interface{}]interface{}, t reflect.Type) {
	// ensure all config fields are defined
	for i := 0; i < t.NumField(); i++ {
		tag := t.Field(i).Tag.Get("mapstructure")
		tagPath := strings.Join(append(path, tag), ".")

		// skip some fields, since there are environment variables we won't override
		if strings.HasPrefix(tagPath, "bifrost.signer.block_scanner") {
			continue
		}
		if strings.HasPrefix(tagPath, "bifrost.mayachain.back_off") {
			continue
		}
		if t.Field(i).Name == "SignerPasswd" {
			continue
		}

		// assert the field is defined in config
		if _, ok := cm[tag]; !ok {
			c.Fatalf("missing default for %s %s", tagPath, t.Field(i).Type)
		}

		// trunk-ignore-all(golangci-lint/forcetypeassert)
		switch t.Field(i).Type.Kind() {

		case reflect.Struct: // recurse if this is a nested struct
			check(c, append(path, tag), cm[tag].(map[interface{}]interface{}), t.Field(i).Type)
		case reflect.Map: // recurse on each value if this is a map
			for k, v := range cm[tag].(map[interface{}]interface{}) {
				check(c, append(path, tag, k.(string)), v.(map[interface{}]interface{}), t.Field(i).Type.Elem())
			}
		}
	}

	// ensure all defaults are defined in config
	for k := range cm {
		found := false
		for i := 0; i < t.NumField(); i++ {
			if t.Field(i).Tag.Get("mapstructure") == k {
				found = true
				break
			}
		}
		if !found {
			c.Fatalf("unknown mapping: %s", strings.Join(append(path, k.(string)), "."))
		}
	}
}

func (Test) TestDashInstantSendWithDefaultsPreservesZeroMinFeeRate(c *C) {
	cfg := DashInstantSendConfiguration{
		MinFeeRateSatPerVByte: 0,
	}
	got := cfg.WithDefaults()
	c.Assert(got.MinFeeRateSatPerVByte, Equals, float64(0))

	cfg.MinFeeRateSatPerVByte = -1
	got = cfg.WithDefaults()
	c.Assert(got.MinFeeRateSatPerVByte, Equals, defaultDashInstantSendMinFeeRateSatPerVByte)

	cfg.MinFeeRateSatPerVByte = math.NaN()
	got = cfg.WithDefaults()
	c.Assert(got.MinFeeRateSatPerVByte, Equals, defaultDashInstantSendMinFeeRateSatPerVByte)

	cfg.MinFeeRateSatPerVByte = math.Inf(1)
	got = cfg.WithDefaults()
	c.Assert(got.MinFeeRateSatPerVByte, Equals, defaultDashInstantSendMinFeeRateSatPerVByte)

	cfg.MinFeeRateSatPerVByte = math.Inf(-1)
	got = cfg.WithDefaults()
	c.Assert(got.MinFeeRateSatPerVByte, Equals, defaultDashInstantSendMinFeeRateSatPerVByte)
}

func (Test) TestValidateObservationFlexibility(c *C) {
	testCases := []struct {
		name       string
		disabled   bool
		blocks     int64
		errPattern string
	}{
		{name: "enabled chain with positive flexibility", blocks: 1},
		{
			name:       "enabled chain with zero flexibility",
			blocks:     0,
			errPattern: `chain BTC: observation_flexibility_blocks must be positive when enabled \(got 0\)`,
		},
		{
			name:       "enabled chain with negative flexibility",
			blocks:     -1,
			errPattern: `chain BTC: observation_flexibility_blocks must be positive when enabled \(got -1\)`,
		},
		{name: "disabled chain with zero flexibility", blocks: 0, disabled: true},
		{name: "disabled chain with negative flexibility", blocks: -1, disabled: true},
	}

	for _, tc := range testCases {
		chain := BifrostChainConfiguration{
			ChainID:  common.BTCChain,
			Disabled: tc.disabled,
			BlockScanner: BifrostBlockScannerConfiguration{
				ObservationFlexibilityBlocks: tc.blocks,
			},
		}
		err := validateObservationFlexibility(chain)
		if tc.errPattern == "" {
			c.Check(err, IsNil, Commentf(tc.name))
			continue
		}
		c.Check(err, ErrorMatches, tc.errPattern, Commentf(tc.name))
	}
}

func (Test) TestEVMChainsDefaultToNoRPCAuth(c *C) {
	// EVM clients send basic auth when username and password are both set, and the
	// default-chain anchor carries the UTXO daemon credentials. Every EVM chain must
	// reset them so that, by default, no Authorization header reaches its RPC. The EVM
	// chains come from common.GetEVMChains, so a new EVM chain is covered without
	// editing this test.
	confMap := map[string]interface{}{}
	c.Assert(yaml.Unmarshal(defaultConfig, &confMap), IsNil)
	bifrost, ok := confMap["bifrost"].(map[interface{}]interface{})
	c.Assert(ok, Equals, true)
	chains, ok := bifrost["chains"].(map[interface{}]interface{})
	c.Assert(ok, Equals, true)

	byChainID := map[common.Chain]map[interface{}]interface{}{}
	for name, raw := range chains {
		chain, ok := raw.(map[interface{}]interface{})
		c.Assert(ok, Equals, true, Commentf("%v", name))
		chainID, ok := chain["chain_id"].(string)
		c.Assert(ok, Equals, true, Commentf("%v.chain_id", name))
		byChainID[common.Chain(strings.ToUpper(chainID))] = chain
	}

	evmChains := common.GetEVMChains()
	c.Assert(len(evmChains) > 0, Equals, true)
	for _, evmChain := range evmChains {
		chain, ok := byChainID[evmChain]
		c.Assert(ok, Equals, true, Commentf("no default config for EVM chain %s", evmChain))
		for _, key := range []string{"authorization_bearer", "username", "password"} {
			value, found := chain[key]
			c.Check(found, Equals, true, Commentf("%s.%s", evmChain, key))
			c.Check(value, Equals, "", Commentf("%s.%s", evmChain, key))
		}
	}
}

func (Test) TestEVMRPCAuthFromEnvironment(c *C) {
	// Operators set the credentials through the environment; the keys must exist in
	// the default config for viper to pick them up.
	env := map[string]string{
		"BIFROST_CHAINS_ARB_AUTHORIZATION_BEARER": "tok-123",
		"BIFROST_CHAINS_ETH_USERNAME":             "alice",
		"BIFROST_CHAINS_ETH_PASSWORD":             "s3cret",
	}
	for key, value := range env {
		c.Assert(os.Setenv(key, value), IsNil)
	}
	defer func() {
		for key := range env {
			c.Check(os.Unsetenv(key), IsNil)
		}
	}()

	Init()
	byChainID := map[common.Chain]BifrostChainConfiguration{}
	for _, chain := range GetBifrost().Chains {
		byChainID[chain.ChainID] = chain
	}
	c.Check(byChainID[common.ARBChain].AuthorizationBearer, Equals, "tok-123")
	c.Check(byChainID[common.ETHChain].UserName, Equals, "alice")
	c.Check(byChainID[common.ETHChain].Password, Equals, "s3cret")
	c.Check(byChainID[common.ETHChain].AuthorizationBearer, Equals, "")
	c.Check(byChainID[common.AVAXChain].UserName, Equals, "")
	c.Check(byChainID[common.AVAXChain].Password, Equals, "")
}

// Every default chain must pass validation once an operator enables it, or
// bifrost exits at start-up.
func (Test) TestDefaultChainsValidWhenEnabled(c *C) {
	v := viper.New()
	v.SetConfigType("yaml")
	c.Assert(v.ReadConfig(bytes.NewBuffer(defaultConfig)), IsNil)
	var cfg Config
	c.Assert(v.Unmarshal(&cfg), IsNil)
	c.Assert(len(cfg.Bifrost.Chains) > 0, Equals, true)

	for name, chain := range cfg.Bifrost.Chains {
		chain.Disabled = false
		c.Check(validateObservationFlexibility(chain), IsNil, Commentf("chain %s", name))
	}
}

func (Test) TestBSCDefaults(c *C) {
	v := viper.New()
	v.SetConfigType("yaml")
	c.Assert(v.ReadConfig(bytes.NewBuffer(defaultConfig)), IsNil)
	var cfg Config
	c.Assert(v.Unmarshal(&cfg), IsNil)

	var bsc *BifrostChainConfiguration
	for _, chain := range cfg.Bifrost.Chains {
		if chain.ChainID.Equals(common.BSCChain) {
			chain := chain
			bsc = &chain
		}
	}
	c.Assert(bsc, NotNil)
	c.Check(bsc.Disabled, Equals, true)
	c.Check(bsc.BlockScanner.ChainID, Equals, common.BSCChain)
	c.Check(bsc.Finality, Equals, "finalized")
	c.Check(bsc.Confirmations, Equals, int64(3))
	c.Check(bsc.ExpectedChainID, Equals, int64(56))
	c.Check(bsc.BlockScanner.GasPriceResolution, Equals, int64(5))
	c.Check(bsc.BlockScanner.MaxReorgRescanBlocks, Equals, int64(600))
	c.Check(bsc.BlockScanner.MaxContractTxLogs, Equals, 200)
	c.Check(bsc.BlockScanner.WhitelistTokens, DeepEquals, []string{
		"0x55d398326f99059fF775485246999027B3197955",
		"0x8AC76a51cc950d9822D68b83fE1Ad97B32Cd580d",
	})
	// once enabled by an operator the scanner settings must validate
	enabled := *bsc
	enabled.Disabled = false
	c.Check(validateObservationFlexibility(enabled), IsNil)

	c.Check(common.Chains(cfg.Bifrost.Metrics.Chains).Has(common.BSCChain), Equals, true)
	// BSC is a MAYAChain chain now: THORChain halts of BSC no longer apply
	for _, chain := range cfg.Bifrost.ExInfo.HaltChainKnownThorchainChains {
		c.Check(common.Chain(chain).Equals(common.BSCChain), Equals, false)
	}
}

// BCH ships disabled, with a confirmation floor and a fee clamp, and is no
// longer a THORChain-only chain for the halt reporter.
func (Test) TestBCHDefaults(c *C) {
	conf := struct {
		Bifrost struct {
			ExInfo struct {
				Known []string `yaml:"haltchain_known_thorchain_chains"`
			} `yaml:"exinfo"`
			Chains map[string]struct {
				ChainID          string `yaml:"chain_id"`
				Disabled         bool   `yaml:"disabled"`
				MinConfirmations int64  `yaml:"min_confirmations"`
				MinSatsPerByte   uint64 `yaml:"min_sats_per_byte"`
				MaxSatsPerByte   uint64 `yaml:"max_sats_per_byte"`
			} `yaml:"chains"`
		} `yaml:"bifrost"`
	}{}
	c.Assert(yaml.Unmarshal(defaultConfig, &conf), IsNil)
	bch, ok := conf.Bifrost.Chains["bch"]
	c.Assert(ok, Equals, true)
	c.Check(bch.ChainID, Equals, "BCH")
	c.Check(bch.Disabled, Equals, true)
	c.Check(bch.MinConfirmations, Equals, int64(6))
	c.Check(bch.MinSatsPerByte, Equals, uint64(2))
	c.Check(bch.MaxSatsPerByte, Equals, uint64(50))
	for _, chain := range conf.Bifrost.ExInfo.Known {
		c.Check(chain, Not(Equals), "BCH")
	}
}

// DCR ships disabled, with confirmation/fee defaults, registered metrics, and
// excluded from THORChain halt reporting.
func (Test) TestDCRDefaults(c *C) {
	v := viper.New()
	v.SetConfigType("yaml")
	c.Assert(v.ReadConfig(bytes.NewReader(defaultConfig)), IsNil)
	var cfg Config
	c.Assert(v.Unmarshal(&cfg), IsNil)

	var dcr *BifrostChainConfiguration
	for _, chain := range cfg.Bifrost.Chains {
		chain := chain
		if chain.ChainID == common.DCRChain {
			dcr = &chain
		}
	}
	c.Assert(dcr, NotNil)
	c.Check(dcr.ChainID, Equals, common.DCRChain)
	c.Check(dcr.Disabled, Equals, true)
	c.Check(dcr.MinConfirmations, Equals, int64(1))
	c.Check(dcr.MinSatsPerByte, Equals, uint64(10))
	c.Check(dcr.MaxSatsPerByte, Equals, uint64(500))

	enabled := *dcr
	enabled.Disabled = false
	c.Check(validateObservationFlexibility(enabled), IsNil)

	// DCR must be registered in bifrost.metrics.chains so Signer.signAndBroadcast
	// never dereferences a nil histogram on the first scheduled DCR outbound.
	c.Check(common.Chains(cfg.Bifrost.Metrics.Chains).Has(common.DCRChain), Equals, true)
	for _, chain := range cfg.Bifrost.ExInfo.HaltChainKnownThorchainChains {
		c.Check(common.Chain(chain).Equals(common.DCRChain), Equals, false)
	}
}
