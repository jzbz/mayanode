package rest

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"

	"github.com/cosmos/cosmos-sdk/client"
	abci "github.com/tendermint/tendermint/abci/types"
	tmbytes "github.com/tendermint/tendermint/libs/bytes"
	rpcclient "github.com/tendermint/tendermint/rpc/client"
	ctypes "github.com/tendermint/tendermint/rpc/core/types"

	"gitlab.com/mayachain/mayanode/x/mayachain/query"
)

type concurrentHeightRPC struct {
	responseHeight int64
	rpcclient.Client
}

func (rpc concurrentHeightRPC) ABCIQueryWithOptions(_ context.Context, _ string, data tmbytes.HexBytes, opts rpcclient.ABCIQueryOptions) (*ctypes.ResultABCIQuery, error) {
	requestURL, err := url.Parse(string(data))
	if err != nil {
		return nil, err
	}
	want := int64(0)
	if value := requestURL.Query().Get("height"); value != "" {
		want, err = strconv.ParseInt(value, 10, 64)
		if err != nil {
			return nil, err
		}
	}
	if opts.Height != want {
		return nil, fmt.Errorf("request for height %d queried height %d", want, opts.Height)
	}
	height := opts.Height
	if rpc.responseHeight != 0 {
		height = rpc.responseHeight
	}
	return &ctypes.ResultABCIQuery{Response: abci.ResponseQuery{Height: height, Value: []byte(strconv.FormatInt(opts.Height, 10))}}, nil
}

func (concurrentHeightRPC) Block(context.Context, *int64) (*ctypes.ResultBlock, error) {
	return nil, nil
}

func TestConcurrentHistoricalAndLatestQueryHeights(t *testing.T) {
	cliCtx := client.Context{}.WithClient(concurrentHeightRPC{}).WithHeight(9999)
	handler := getHandlerWrapper(query.QueryChainHeights, "mayachain", cliCtx)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for index := 0; index < 32; index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			for iteration := 0; iteration < 16; iteration++ {
				path, want := "/mayachain/lastblock/ZEC", "0"
				if index%2 != 0 {
					want = strconv.Itoa(100 + index)
					path += "?height=" + want
				}
				response := httptest.NewRecorder()
				handler(response, httptest.NewRequest(http.MethodGet, path, nil))
				if response.Code != http.StatusOK || response.Body.String() != want || response.Header().Get("X-Mayachain-Query-Height") != want {
					t.Errorf("%s: status %d, body %s", path, response.Code, response.Body.String())
				}
			}
		}(index)
	}
	close(start)
	wg.Wait()
	if cliCtx.Height != 9999 {
		t.Errorf("original context changed to height %d", cliCtx.Height)
	}
}

func TestQueryInvalidHeight(t *testing.T) {
	handler := getHandlerWrapper(query.QueryChainHeights, "mayachain", client.Context{})
	response := httptest.NewRecorder()
	handler(response, httptest.NewRequest(http.MethodGet, "/mayachain/lastblock/ZEC?height=invalid", nil))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid height status %d", response.Code)
	}
}

func TestQueryHeightHeaderUsesABCIResponse(t *testing.T) {
	ctx := client.Context{}.WithClient(concurrentHeightRPC{responseHeight: 1238})
	handler := getHandlerWrapper(query.QueryVersion, "mayachain", ctx)
	response := httptest.NewRecorder()
	handler(response, httptest.NewRequest(http.MethodGet, "/mayachain/version?height=1237", nil))
	if response.Code != http.StatusOK || response.Header().Get("X-Mayachain-Query-Height") != "1238" {
		t.Fatalf("query proof echoed requested height: status=%d header=%s", response.Code, response.Header().Get("X-Mayachain-Query-Height"))
	}
}
