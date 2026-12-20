// This client uses only the public mocknet mnemonics.
package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/opt"
	"github.com/syndtr/goleveldb/leveldb/util"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	prefix "gitlab.com/mayachain/mayanode/cmd"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	sim "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/utxo"
	mt "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

func run() error {
	if prefix.Bech32PrefixAccAddr != "tmaya" {
		return fmt.Errorf("this public-key test client requires -tags mocknet")
	}
	if len(os.Args) < 3 {
		return fmt.Errorf("usage: client address|deposit|mimir|zec account [arguments]")
	}
	if os.Args[1] == "txid" {
		raw, err := hex.DecodeString(os.Args[2])
		if err != nil {
			return err
		}
		txid, err := zec.TxidFromRaw(raw)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"txid": txid})
	}
	if os.Args[1] == "checkpoint" || os.Args[1] == "reservations" {
		database, err := leveldb.OpenFile(os.Args[2], &opt.Options{ReadOnly: true})
		if err != nil {
			return err
		}
		defer database.Close()
		prefix := "txout-v4-"
		if os.Args[1] == "reservations" {
			prefix = "pendingtx-"
		}
		iterator := database.NewIterator(util.BytesPrefix([]byte(prefix)), nil)
		defer iterator.Release()
		records := []json.RawMessage{}
		for iterator.Next() {
			decoded := append([]byte(nil), iterator.Value()...)
			var decodeErr error
			if os.Args[1] == "checkpoint" {
				decoded, decodeErr = common.Decrypt(decoded, "1passw0rd1")
			}
			if decodeErr != nil {
				return decodeErr
			}
			records = append(records, json.RawMessage(decoded))
		}
		if err := iterator.Error(); err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(records)
	}
	endings := map[string]string{"dog": "fossil", "cat": "crawl", "fox": "filter", "pig": "quick", "frog": "flat", "master": "notice", "bird": "asthma"}
	name := os.Args[2]
	ending, ok := endings[name]
	if !ok {
		return fmt.Errorf("unknown public mocknet account %q", name)
	}
	cfg := cosmos.GetConfig()
	cfg.SetBech32PrefixForAccount(prefix.Bech32PrefixAccAddr, prefix.Bech32PrefixAccPub)
	cfg.SetBech32PrefixForValidator(prefix.Bech32PrefixValAddr, prefix.Bech32PrefixValPub)
	cfg.SetBech32PrefixForConsensusNode(prefix.Bech32PrefixConsAddr, prefix.Bech32PrefixConsPub)
	cfg.SetCoinType(prefix.BASEChainCoinType)
	cfg.SetPurpose(prefix.BASEChainCoinPurpose)
	cfg.Seal()
	config.Init()
	if err := zec.InitZec(); err != nil {
		return err
	}
	constructors := map[common.Chain]sim.LiteChainClientConstructor{}
	if os.Args[1] == "zec" {
		constructors[common.ZECChain] = utxo.NewConstructor(os.Getenv("ZEC_RPC"))
	}
	account := sim.NewAccount(strings.Repeat(name+" ", 23)+ending, constructors)
	address, err := account.GetAddress(common.BASEChain)
	if err != nil {
		return err
	}
	signer, err := address.AccAddress()
	if err != nil {
		return err
	}
	result := map[string]string{}
	switch os.Args[1] {
	case "address":
		zaddr, addrErr := account.GetAddress(common.ZECChain)
		if addrErr != nil {
			return addrErr
		}
		result["maya"] = address.String()
		result["zec"] = zaddr.String()
	case "deposit":
		if len(os.Args) != 5 {
			return fmt.Errorf("deposit needs amount and memo")
		}
		amount, parseErr := strconv.ParseUint(os.Args[3], 10, 64)
		if parseErr != nil {
			return parseErr
		}
		txid, sendErr := account.Mayachain.Broadcast(mt.NewMsgDeposit(common.NewCoins(common.NewCoin(common.BaseAsset(), cosmos.NewUint(amount))), os.Args[4], signer))
		if sendErr != nil {
			return sendErr
		}
		result["txid"] = txid.String()
	case "mimir":
		if len(os.Args) != 5 {
			return fmt.Errorf("mimir needs key and value")
		}
		value, parseErr := strconv.ParseInt(os.Args[4], 10, 64)
		if parseErr != nil {
			return parseErr
		}
		txid, sendErr := account.Mayachain.Broadcast(mt.NewMsgMimir(os.Args[3], value, signer))
		if sendErr != nil {
			return sendErr
		}
		result["txid"] = txid.String()
	case "zec":
		if len(os.Args) != 6 {
			return fmt.Errorf("zec needs amount destination memo")
		}
		amount, parseErr := strconv.ParseUint(os.Args[3], 10, 64)
		if parseErr != nil {
			return parseErr
		}
		client := account.ChainClients[common.ZECChain]
		raw, signErr := client.SignTx(sim.SimTx{Chain: common.ZECChain, ToAddress: common.Address(os.Args[4]), Coin: common.NewCoin(common.ZECAsset, cosmos.NewUint(amount)), Memo: os.Args[5]})
		if signErr != nil {
			return signErr
		}
		txid, sendErr := client.BroadcastTx(raw)
		if sendErr != nil {
			return sendErr
		}
		result["txid"] = txid
	default:
		return fmt.Errorf("unknown operation %q", os.Args[1])
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
