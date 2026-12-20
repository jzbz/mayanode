package types

import (
	"encoding/json"
	"fmt"

	"github.com/blang/semver"
	"gitlab.com/mayachain/mayanode/common"
)

// ExInfo structure is to hold all the information necessary to report external information to MayaNode
type ExInfo struct {
	ReasonID int64        `json:"reason_id"`
	Height   int64        `json:"height"`
	Chain    common.Chain `json:"chain"`
	Data     string       `json:"data"`
}

func NewExInfo(reasonID int64, height int64, chain common.Chain, data string) ExInfo {
	return ExInfo{
		ReasonID: reasonID,
		Height:   height,
		Chain:    chain,
		Data:     data,
	}
}

const (
	_ = iota
	HaltChainExInfoReasonID
	SolvencyExInfoReasonID
)

var validReasonsV135 = map[int64]struct{}{
	HaltChainExInfoReasonID: {},
	SolvencyExInfoReasonID:  {},
}

func IsValidExInfoReason(reasonID int64, version semver.Version) bool {
	isValidReason := false
	switch {
	case version.GTE(semver.MustParse("1.135.0")): // zoly/unify-solvency-checks (MR !698)
		_, isValidReason = validReasonsV135[reasonID]
	default:
		_, isValidReason = validReasonsV1[reasonID]
	}
	return isValidReason
}

type ExInfoHaltChain struct {
	Halt bool `json:"halt"`
}

type ExInfoSolvency struct {
	PubKey common.PubKey `json:"pub_key"`
	Coins  common.Coins  `json:"coins"`
}

func (e ExInfo) String() string {
	return GetExInfoString(e.ReasonID, e.Height, e.Chain, e.Data)
}

func GetExInfoString(reasonID, height int64, chain common.Chain, data string) string {
	part1 := fmt.Sprintf("ReasonID: %d, Height: %d, Chain: %s", reasonID, height, chain)
	var part2 string
	switch reasonID {
	case HaltChainExInfoReasonID:
		exInfoHaltChain := ExInfoHaltChain{}
		if err := json.Unmarshal([]byte(data), &exInfoHaltChain); err == nil {
			part2 = fmt.Sprintf(" | Halt: %t", exInfoHaltChain.Halt)
		}
	case SolvencyExInfoReasonID:
		exInfoSolvency := ExInfoSolvency{}
		if err := json.Unmarshal([]byte(data), &exInfoSolvency); err == nil {
			part2 = fmt.Sprintf(" | Coins: %s, PubKey: %s", exInfoSolvency.Coins, exInfoSolvency.PubKey)
		}
	default:
		part2 = " | invalid data"
	}
	return part1 + part2
}
