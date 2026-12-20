package bitcoin

import (
	"reflect"
	"time"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
)

// NewClient must give every daemon RPC call a deadline (THORNode 8d219c074).
func (s *BitcoinSuite) TestNewClientSetsRPCTimeout(c *C) {
	httpClient := reflect.ValueOf(s.client.client).Elem().FieldByName("httpClient")
	c.Assert(httpClient.IsNil(), Equals, false)
	timeout := time.Duration(httpClient.Elem().FieldByName("Timeout").Int())
	c.Assert(timeout, Equals, utxo.RPCTimeout(s.cfg.BlockScanner.HTTPRequestTimeout))
	c.Assert(timeout > 0, Equals, true)
}
