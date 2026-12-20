package eddsa

import (
	"math/big"
	"sync"
	"testing"

	btss "gitlab.com/thorchain/tss/tss-lib-private.git/v3/tss"

	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/common"
)

// startPanicParty is a btss.Party whose Start panics, standing in for a
// tss-lib panic while a keysign party is being started.
type startPanicParty struct {
	*btss.BaseParty
	id *btss.PartyID
}

func (p *startPanicParty) Start() *btss.Error { panic("boom: simulated tss-lib panic") }
func (p *startPanicParty) UpdateFromBytes(_ []byte, _ *btss.PartyID, _ bool) (bool, *btss.Error) {
	return true, nil
}
func (p *startPanicParty) Update(_ btss.ParsedMessage) (bool, *btss.Error)       { return true, nil }
func (p *startPanicParty) StoreMessage(_ btss.ParsedMessage) (bool, *btss.Error) { return true, nil }
func (p *startPanicParty) FirstRound() btss.Round                                { return nil }
func (p *startPanicParty) PartyID() *btss.PartyID                                { return p.id }

// TestStartBatchSigningRecoversPartyStartPanic covers a party whose Start
// panics, the keysign must fail instead of the panic killing the process.
func TestStartBatchSigningRecoversPartyStartPanic(t *testing.T) {
	ks := NewTssKeySign("localP2PID", common.TssConfig{}, nil, make(chan struct{}), "msgID", nil, nil, nil, 1)
	partyMap := new(sync.Map)
	partyMap.Store("msg", &startPanicParty{
		BaseParty: &btss.BaseParty{},
		id:        btss.NewPartyID("0", "", big.NewInt(1)),
	})
	if ks.startBatchSigning(partyMap, 1) {
		t.Fatal("expected start batch signing to fail")
	}
}
