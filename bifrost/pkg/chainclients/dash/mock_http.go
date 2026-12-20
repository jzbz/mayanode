package dash

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/common"
)

type jsonmap map[string]interface{}

// mockMimirValues lets tests control what the mock mayanode returns for each
// InstantSend mimir key; -1 mirrors the chain's "unset" sentinel.
var mockMimirValues = map[string]int64{
	DashInstantSendEnabledMimirKey:       -1,
	DashInstantSendUSDThresholdMimirKey:  -1,
	DashInstantSendMinFeeRateMimirKey:    -1,
	DashInstantSendMaxMempoolAgeMimirKey: -1,
}

// mockListUnspent, when non-nil, replaces the listunspent fixture so a test can model a
// specific vault UTXO set. Tests that set it must reset it to nil when done.
var mockListUnspent []jsonmap

// fixtureCache caches fixture data to avoid repeated disk reads
var fixtureCache = struct {
	sync.RWMutex
	data map[string][]byte
}{
	data: make(map[string][]byte),
}

// getCachedFixture returns fixture data from cache or reads from disk if not cached
func getCachedFixture(path string, c *C) []byte {
	// Check cache first
	fixtureCache.RLock()
	content, exists := fixtureCache.data[path]
	fixtureCache.RUnlock()

	if exists {
		return content
	}

	// Read from disk if not in cache
	fullPath := "../../../../test/fixtures" + path
	content, err := os.ReadFile(fullPath)
	if err != nil {
		c.Fatal(err)
	}

	// Cache the content
	fixtureCache.Lock()
	fixtureCache.data[path] = content
	fixtureCache.Unlock()

	return content
}

func mockHttpResponses(c *C) http.HandlerFunc {
	return func(rw http.ResponseWriter, req *http.Request) {
		fixture := func(path string) {
			content := getCachedFixture(path, c)
			rw.Header().Set("Content-Type", "application/json")
			if _, err := rw.Write(content); err != nil {
				c.Fatal(err)
			}
		}

		mockDashNodeResponse := func() {
			r := struct {
				Method string        `json:"method"`
				Params []interface{} `json:"params"`
			}{}

			err := json.NewDecoder(req.Body).Decode(&r)
			c.Assert(err, IsNil)

			switch r.Method {
			case "createwallet":
				fixture("/dash/createwallet.json")
			case "getnetworkinfo":
				fixture("/dash/getnetworkinfo.json")
			case "getblockhash":
				fixture("/dash/blockhash.json")
			case "getbestblockhash":
				fixture("/dash/getbestblockhash.json")
			case "getbestchainlock":
				fixture("/dash/getbestchainlock.json")
			case "getblock":
				verbosity := "0"
				if len(r.Params) >= 2 {
					verbosity = fmt.Sprintf("%v", r.Params[1])
				}
				switch verbosity {
				case "2":
					fixture("/dash/block_verbose.json")
				default:
					fixture("/dash/block.json")
				}
			case "getrawtransaction":
				txid := ""
				if len(r.Params) >= 1 {
					txid = fmt.Sprintf("%v", r.Params[0])
				}
				fixtureTxids := []string{"5da7", "5e6d", "8b3e", "9d34", "937c", "f3fc", "0a0a"}
				for _, fixtureTxid := range fixtureTxids {
					if strings.HasPrefix(txid, fixtureTxid) {
						fixture("/dash/tx-" + fixtureTxid + ".json")
						return
					}
				}
				fixture("/dash/tx.json")
			case "getislocks":
				// Model Dash's getislocks batch response so InstantSend tests can
				// validate cycle-hash observation height without a live dashd.
				txids := []string{}
				if len(r.Params) >= 1 {
					if items, ok := r.Params[0].([]interface{}); ok {
						for _, item := range items {
							txids = append(txids, fmt.Sprintf("%v", item))
						}
					}
				}
				locks := make([]interface{}, 0, len(txids))
				for _, txid := range txids {
					if txid == "b4c78aac6d5003f969d78c74920b0a47cc92d852ddc7a11d28141a71dafbe632" {
						locks = append(locks, jsonmap{
							"txid":   txid,
							"id":     "islock-request-id",
							"inputs": []jsonmap{},
							// Match the block fixture hash so tests pin observed
							// height to the lock cycle block.
							"cycleHash": "0000000000000002cb2f0d030e9744cd6d93b913b80958b232e4f0b84d828ecf",
							"signature": "signature",
							"hex":       "010203",
						})
						continue
					}
					locks = append(locks, "None")
				}
				response, _ := json.Marshal(jsonmap{
					"result": locks,
					"error":  nil,
					"id":     1,
				})
				_, err := rw.Write(response)
				c.Assert(err, IsNil)
			case "getblockcount":
				fixture("/dash/blockcount.json")
			case "importaddress":
				fixture("/dash/importaddress.json")
			case "getblockstats":
				fixture("/dash/blockstats.json")
			case "sendrawtransaction":
				fixture("/dash/sendrawtransaction.json")
			case "estimatesmartfee":
				fixture("/dash/estimatesmartfee.json")
			case "listunspent":
				if mockListUnspent != nil {
					rw.Header().Set("Content-Type", "application/json")
					if err := json.NewEncoder(rw).Encode(jsonmap{"result": mockListUnspent, "error": nil, "id": 1}); err != nil {
						c.Fatal(err)
					}
					return
				}
				fixture("/dash/listunspent.json")
			case "getrawmempool":
				fixture("/dash/getrawmempool_verbose.json")
			default:
				c.Fatalf("Dash node response for method '%s' has not been mocked.", r.Method)
			}
		}

		mockThorchainResponse := func() {
			switch {
			case req.RequestURI == "/mayachain/lastblock":
				fixture("/endpoints/lastblock/dash.json")

			case req.RequestURI == mayaclient.PoolsEndpoint:
				fixture("/endpoints/pools/pools.json")

			case req.RequestURI == "/mayachain/mimir/key/MaxUTXOsToSpend":
				_, err := rw.Write([]byte(`-1`))
				c.Assert(err, IsNil)

			case strings.HasPrefix(req.RequestURI, "/mayachain/mimir/key/DashInstantSend"):
				key := strings.TrimPrefix(req.RequestURI, "/mayachain/mimir/key/")
				value, ok := mockMimirValues[key]
				if !ok {
					c.Fatalf("No mimir value mocked for key '%s'.", key)
				}
				_, err := fmt.Fprintf(rw, "%d", value)
				c.Assert(err, IsNil)

			case req.RequestURI == "/txs":
				response, _ := json.Marshal(jsonmap{
					"height": "1",
					"txhash": "AAAA000000000000000000000000000000000000000000000000000000000000",
					"logs": []jsonmap{
						{
							"success": "true",
							"log":     "",
						},
					},
				})
				_, err := rw.Write(response)
				c.Assert(err, IsNil)

			case req.RequestURI == "/mayachain/vaults/tmayapub1addwnpepqwznsrgk2t5vn2cszr6ku6zned6tqxknugzw3vhdcjza284d7djp59sf99q/signers":
				_, err := rw.Write([]byte("[]"))
				c.Assert(err, IsNil)

			case req.RequestURI == "/mayachain/version":
				fixture("/endpoints/version/version.json")

			case strings.HasPrefix(req.RequestURI, "/mayachain/node/"):
				fixture("/endpoints/nodeaccount/template.json")

			case strings.HasPrefix(req.RequestURI, "/auth/accounts/"):
				response, _ := json.Marshal(jsonmap{
					"jsonrpc": "2.0",
					"id":      "",
					"result": jsonmap{
						"height": 0,
						"result": jsonmap{
							"value": jsonmap{
								"account_number": "0",
								"sequence":       "0",
							},
						},
					},
				})
				_, err := rw.Write(response)
				c.Assert(err, IsNil)

			case strings.HasPrefix(req.RequestURI, mayaclient.AsgardVault):
				fixture("/endpoints/vaults/asgard.json")

			case strings.HasPrefix(req.RequestURI, "/mayachain/vaults") &&
				strings.HasSuffix(req.RequestURI, "/signers"):
				fixture("/endpoints/tss/keysign_party.json")

			case strings.HasPrefix(req.RequestURI, "/mayachain/vaults") &&
				strings.HasSuffix(req.RequestURI, "/pubkeys"):
				if common.CurrentChainNetwork == common.MainNet {
					fixture("/endpoints/vaults/pubKeys-Mainnet.json")
				} else {
					fixture("/endpoints/vaults/pubKeys.json")
				}

			default:
				c.Fatalf("No Thorchain response for uri '%s' has been mocked.", req.RequestURI)
			}
		}

		if req.RequestURI == "/" {
			mockDashNodeResponse()
		} else {
			mockThorchainResponse()
		}
	}
}
