package signer

import (
	"fmt"
	"sync"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/constants"
)

// ConstantsProvider which will query mayachain to get the constants value per request
// it will also cache the constant values internally
type ConstantsProvider struct {
	requestHeight int64 // the block height last request to mayachain to retrieve constant values
	bridge        mayaclient.MayachainBridge
	constantsLock *sync.Mutex
	constants     map[string]int64 // the constant values get from mayachain and cached in memory
}

// NewConstantsProvider create a new instance of ConstantsProvider
func NewConstantsProvider(bridge mayaclient.MayachainBridge) *ConstantsProvider {
	return &ConstantsProvider{
		constants:     make(map[string]int64),
		requestHeight: 0,
		bridge:        bridge,
		constantsLock: &sync.Mutex{},
	}
}

// GetInt64Value get the constant value that match the given key
func (cp *ConstantsProvider) GetInt64Value(mayachainBlockHeight int64, key constants.ConstantName) (int64, error) {
	if err := cp.EnsureConstants(mayachainBlockHeight); err != nil {
		return 0, fmt.Errorf("fail to get constants from mayachain: %w", err)
	}
	cp.constantsLock.Lock()
	defer cp.constantsLock.Unlock()
	return cp.constants[key.String()], nil
}

func (cp *ConstantsProvider) EnsureConstants(mayachainBlockHeight int64) error {
	cp.constantsLock.Lock()
	requestHeight := cp.requestHeight
	churnInterval := cp.constants[constants.ChurnInterval.String()]
	cp.constantsLock.Unlock()
	if requestHeight == 0 {
		return cp.getConstantsFromMayachain(mayachainBlockHeight)
	}
	// mayachain will have new version and constants only when new node get rotated in , and the new version get consensus
	if mayachainBlockHeight-requestHeight < churnInterval {
		return nil
	}
	return cp.getConstantsFromMayachain(mayachainBlockHeight)
}

func (cp *ConstantsProvider) getConstantsFromMayachain(height int64) error {
	constants, err := cp.bridge.GetConstants()
	if err != nil {
		return fmt.Errorf("fail to get constants: %w", err)
	}
	cp.constantsLock.Lock()
	defer cp.constantsLock.Unlock()
	cp.constants = constants
	cp.requestHeight = height
	return nil
}
