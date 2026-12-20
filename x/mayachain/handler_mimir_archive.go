package mayachain

import (
	"fmt"
	"strconv"
	"strings"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

func (h MimirHandler) validateV95(ctx cosmos.Context, msg MsgMimir) error {
	if err := msg.ValidateBasic(); err != nil {
		return err
	}
	if !mimirValidKeyV95(msg.Key) || len(msg.Key) > 64 {
		return cosmos.ErrUnknownRequest("invalid mimir key")
	}
	if !isAdmin(msg.Signer) && !isSignedByActiveNodeAccounts(ctx, h.mgr.Keeper(), msg.GetSigners()) {
		return cosmos.ErrUnauthorized(fmt.Sprintf("%s is not authorizaed", msg.Signer))
	}
	return nil
}

func (h MimirHandler) validateV109(ctx cosmos.Context, msg MsgMimir) error {
	if err := msg.ValidateBasic(); err != nil {
		return err
	}
	if !mimirValidKeyV109(msg.Key) || len(msg.Key) > 64 {
		return cosmos.ErrUnknownRequest("invalid mimir key")
	}
	if !isAdmin(msg.Signer) {
		if !isSignedByActiveNodeAccounts(ctx, h.mgr.Keeper(), msg.GetSigners()) {
			return cosmos.ErrUnauthorized(fmt.Sprintf("%s is not authorizaed", msg.Signer))
		}

		// Check if mimir key starts with SymbolicNodeMimirValue
		if msg.Key[:len(constants.SymbolicNodeMimirValue)] != constants.SymbolicNodeMimirValue {
			return errInvalidSymbolicNodeMimirValue
		}
	}
	return nil
}

func (h MimirHandler) handleV92(ctx cosmos.Context, msg MsgMimir) error {
	// Get the current Mimir key value if it exists.
	currentMimirValue, _ := h.mgr.Keeper().GetMimir(ctx, msg.Key)
	// Here, an error is assumed to mean the Mimir key is currently unset.
	if isAdmin(msg.Signer) {
		// If the Mimir key is already the submitted value, don't do anything further.
		// if msg.Value == currentMimirValue {
		// 	return nil
		// }
		// nodeMimirs, err := h.mgr.Keeper().GetNodeMimirs(ctx, msg.Key)
		// if err != nil {
		// 	ctx.Logger().Error("fail to get node mimirs", "error", err)
		// 	return err
		// }
		// activeNodes, err := h.mgr.Keeper().ListActiveValidators(ctx)
		// if err != nil {
		// 	ctx.Logger().Error("fail to list active validators", "error", err)
		// 	return err
		// }
		// currentSuperMajorityValue, currentlyHasSuperMajority := nodeMimirs.HasSuperMajority(msg.Key, activeNodes.GetNodeAddresses())
		// if currentlyHasSuperMajority && (msg.Value != currentSuperMajorityValue) {
		// 	ctx.Logger().With("key", msg.Key).
		// 		With("consensus_value", currentMimirValue).
		// 		Info("admin mimir should not be able to override node voted mimir value")
		// 	return nil
		// }
		// Deleting or setting Mimir key value, and emitting a SetMimir event.
		if msg.Value < 0 {
			_ = h.mgr.Keeper().DeleteMimir(ctx, msg.Key)
		} else {
			h.mgr.Keeper().SetMimir(ctx, msg.Key, msg.Value)
			if strings.ToUpper(msg.Key) == "IBCRECEIVEENABLED" || strings.ToUpper(msg.Key) == "IBCSENDENABLED" {
				h.setIBCTransfer(ctx, msg.Key, msg.Value)
			}
		}

		mimirEvent := NewEventSetMimir(strings.ToUpper(msg.Key), strconv.FormatInt(msg.Value, 10))
		if err := h.mgr.EventMgr().EmitEvent(ctx, mimirEvent); err != nil {
			ctx.Logger().Error("fail to emit set_mimir event", "error", err)
			return nil
		}

	} else {
		// Cost and emitting of SetNodeMimir, even if a duplicate
		// (for instance if needed to confirm a new supermajority after a node number decrease).
		nodeAccount, err := h.mgr.Keeper().GetNodeAccount(ctx, msg.Signer)
		if err != nil {
			ctx.Logger().Error("fail to get node account", "error", err, "address", msg.Signer.String())
			return cosmos.ErrUnauthorized(fmt.Sprintf("%s is not authorized", msg.Signer))
		}

		c, err := h.mgr.Keeper().GetMimir(ctx, constants.NativeTransactionFee.String())
		if err != nil {
			ctx.Logger().Error("fail to get mimir", "error", err)
		}
		if c < 0 {
			c = h.mgr.GetConstants().GetInt64Value(constants.NativeTransactionFee)
		}
		cost := cosmos.NewUint(uint64(c))
		coin := common.NewCoin(common.BaseNative, cost)
		if !cost.IsZero() {
			if err = h.mgr.Keeper().SendFromAccountToModule(ctx, nodeAccount.NodeAddress, ReserveName, common.NewCoins(coin)); err != nil {
				ctx.Logger().Error("fail to transfer funds from bond to reserve", "error", err)
				return err
			}
		}

		if err = h.mgr.Keeper().SetNodeMimir(ctx, msg.Key, msg.Value, msg.Signer); err != nil {
			ctx.Logger().Error("fail to save node mimir", "error", err)
			return err
		}
		nodeMimirEvent := NewEventSetNodeMimir(strings.ToUpper(msg.Key), strconv.FormatInt(msg.Value, 10), msg.Signer.String())
		if err = h.mgr.EventMgr().EmitEvent(ctx, nodeMimirEvent); err != nil {
			ctx.Logger().Error("fail to emit set_node_mimir event", "error", err)
			return err
		}

		tx := common.Tx{}
		tx.ID = common.BlankTxID
		tx.ToAddress = common.Address(nodeAccount.String())
		if err = h.mgr.EventMgr().EmitBondEvent(ctx, h.mgr, common.BaseNative, cost, BondCost, tx); err != nil {
			ctx.Logger().Error("fail to emit bond event", "error", err)
			return err
		}
		// If the Mimir key is already the submitted value, don't do anything further.
		if msg.Value == currentMimirValue {
			return nil
		}

		// Get the current Active Node supermajority Mimir key value if it exists.
		// This code needs to be duplicated, since run either for Admin or only after SetNodeMimir.
		nodeMimirs, err := h.mgr.Keeper().GetNodeMimirs(ctx, msg.Key)
		if err != nil {
			ctx.Logger().Error("fail to get node mimirs", "error", err)
			return err
		}
		activeNodes, err := h.mgr.Keeper().ListActiveValidators(ctx)
		if err != nil {
			ctx.Logger().Error("fail to list active validators", "error", err)
			return err
		}
		currentSuperMajorityValue, currentlyHasSuperMajority := nodeMimirs.HasSuperMajority(msg.Key, activeNodes.GetNodeAddresses())
		// if the given key doesn't have super majority , then it shall return
		if !currentlyHasSuperMajority {
			return nil
		}
		// Given that there is an active Node super majority,
		// a Node must only change the Mimir key value when changing it to the super majority value.
		if currentlyHasSuperMajority && (currentMimirValue == currentSuperMajorityValue) {
			return nil
		}
		// after this point , means node mimir reach consensus for the first time
		// set admin mimir to lock in the value
		// setting Mimir key value, and emitting a SetMimir event.
		// if admin override node mimir voted value , and node vote again , it will then reset the admin mimir
		h.mgr.Keeper().SetMimir(ctx, msg.Key, currentSuperMajorityValue)
		mimirEvent := NewEventSetMimir(strings.ToUpper(msg.Key), strconv.FormatInt(msg.Value, 10))
		if err := h.mgr.EventMgr().EmitEvent(ctx, mimirEvent); err != nil {
			ctx.Logger().Error("fail to emit set_mimir event", "error", err)
		}
	}

	return nil
}

func (h MimirHandler) validateV124(ctx cosmos.Context, msg MsgMimir) error {
	if err := msg.ValidateBasic(); err != nil {
		return err
	}
	if !mimirValidKeyV109(msg.Key) || len(msg.Key) > 64 {
		return cosmos.ErrUnknownRequest("invalid mimir key")
	}
	if !isAdmin(msg.Signer) {
		if !isSignedByActiveNodeAccounts(ctx, h.mgr.Keeper(), msg.GetSigners()) {
			return cosmos.ErrUnauthorized(fmt.Sprintf("%s is not authorized", msg.Signer))
		}

		// Check if mimir key starts with SymbolicNodeMimirValue
		if msg.Key[:len(constants.SymbolicNodeMimirValue)] != constants.SymbolicNodeMimirValue {
			return errInvalidSymbolicNodeMimirValue
		}
	}
	return nil
}

func (h MimirHandler) handleV124(ctx cosmos.Context, msg MsgMimir) error {
	// Get the current Mimir key value if it exists.
	currentMimirValue, _ := h.mgr.Keeper().GetMimir(ctx, msg.Key)
	// Here, an error is assumed to mean the Mimir key is currently unset.
	if isAdmin(msg.Signer) {
		// If the Mimir key is already the submitted value, don't do anything further.
		// if msg.Value == currentMimirValue {
		// 	return nil
		// }
		// nodeMimirs, err := h.mgr.Keeper().GetNodeMimirs(ctx, msg.Key)
		// if err != nil {
		// 	ctx.Logger().Error("fail to get node mimirs", "error", err)
		// 	return err
		// }
		// activeNodes, err := h.mgr.Keeper().ListActiveValidators(ctx)
		// if err != nil {
		// 	ctx.Logger().Error("fail to list active validators", "error", err)
		// 	return err
		// }
		// currentSuperMajorityValue, currentlyHasSuperMajority := nodeMimirs.HasSuperMajority(msg.Key, activeNodes.GetNodeAddresses())
		// if currentlyHasSuperMajority && (msg.Value != currentSuperMajorityValue) {
		// 	ctx.Logger().With("key", msg.Key).
		// 		With("consensus_value", currentMimirValue).
		// 		Info("admin mimir should not be able to override node voted mimir value")
		// 	return nil
		// }
		// Deleting or setting Mimir key value, and emitting a SetMimir event.
		if msg.Value < 0 {
			_ = h.mgr.Keeper().DeleteMimir(ctx, msg.Key)
		} else {
			h.mgr.Keeper().SetMimir(ctx, msg.Key, msg.Value)
			if strings.ToUpper(msg.Key) == "IBCRECEIVEENABLED" || strings.ToUpper(msg.Key) == "IBCSENDENABLED" {
				h.setIBCTransfer(ctx, msg.Key, msg.Value)
			}
		}

		mimirEvent := NewEventSetMimir(strings.ToUpper(msg.Key), strconv.FormatInt(msg.Value, 10))
		if err := h.mgr.EventMgr().EmitEvent(ctx, mimirEvent); err != nil {
			ctx.Logger().Error("fail to emit set_mimir event", "error", err)
			return nil
		}

	} else {
		// Cost and emitting of SetNodeMimir, even if a duplicate
		// (for instance if needed to confirm a new supermajority after a node number decrease).
		nodeAccount, err := h.mgr.Keeper().GetNodeAccount(ctx, msg.Signer)
		if err != nil {
			ctx.Logger().Error("fail to get node account", "error", err, "address", msg.Signer.String())
			return cosmos.ErrUnauthorized(fmt.Sprintf("%s is not authorized", msg.Signer))
		}

		cost := h.mgr.Keeper().GetNativeTxFee(ctx)
		coin := common.NewCoin(common.BaseNative, cost)
		if !cost.IsZero() {
			if err = h.mgr.Keeper().SendFromAccountToModule(ctx, nodeAccount.NodeAddress, ReserveName, common.NewCoins(coin)); err != nil {
				ctx.Logger().Error("fail to transfer funds from bond to reserve", "error", err)
				return err
			}
		}

		if err = h.mgr.Keeper().SetNodeMimir(ctx, msg.Key, msg.Value, msg.Signer); err != nil {
			ctx.Logger().Error("fail to save node mimir", "error", err)
			return err
		}
		nodeMimirEvent := NewEventSetNodeMimir(strings.ToUpper(msg.Key), strconv.FormatInt(msg.Value, 10), msg.Signer.String())
		if err = h.mgr.EventMgr().EmitEvent(ctx, nodeMimirEvent); err != nil {
			ctx.Logger().Error("fail to emit set_node_mimir event", "error", err)
			return err
		}

		tx := common.Tx{}
		tx.ID = common.BlankTxID
		tx.ToAddress = common.Address(nodeAccount.String())
		if err = h.mgr.EventMgr().EmitBondEvent(ctx, h.mgr, common.BaseNative, cost, BondCost, tx); err != nil {
			ctx.Logger().Error("fail to emit bond event", "error", err)
			return err
		}
		// If the Mimir key is already the submitted value, don't do anything further.
		if msg.Value == currentMimirValue {
			return nil
		}

		// Get the current Active Node supermajority Mimir key value if it exists.
		// This code needs to be duplicated, since run either for Admin or only after SetNodeMimir.
		nodeMimirs, err := h.mgr.Keeper().GetNodeMimirs(ctx, msg.Key)
		if err != nil {
			ctx.Logger().Error("fail to get node mimirs", "error", err)
			return err
		}
		activeNodes, err := h.mgr.Keeper().ListActiveValidators(ctx)
		if err != nil {
			ctx.Logger().Error("fail to list active validators", "error", err)
			return err
		}
		currentSuperMajorityValue, currentlyHasSuperMajority := nodeMimirs.HasSuperMajority(msg.Key, activeNodes.GetNodeAddresses())
		// if the given key doesn't have super majority , then it shall return
		if !currentlyHasSuperMajority {
			return nil
		}
		// Given that there is an active Node super majority,
		// a Node must only change the Mimir key value when changing it to the super majority value.
		if currentlyHasSuperMajority && (currentMimirValue == currentSuperMajorityValue) {
			return nil
		}
		// after this point , means node mimir reach consensus for the first time
		// set admin mimir to lock in the value
		// setting Mimir key value, and emitting a SetMimir event.
		// if admin override node mimir voted value , and node vote again , it will then reset the admin mimir
		h.mgr.Keeper().SetMimir(ctx, msg.Key, currentSuperMajorityValue)
		mimirEvent := NewEventSetMimir(strings.ToUpper(msg.Key), strconv.FormatInt(msg.Value, 10))
		if err := h.mgr.EventMgr().EmitEvent(ctx, mimirEvent); err != nil {
			ctx.Logger().Error("fail to emit set_mimir event", "error", err)
		}
	}

	return nil
}
