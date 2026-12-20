import argparse
import functools
import json
import logging
import os
import socket
import sys
import time
from urllib.parse import urlparse

import requests
from eth_typing import ChecksumAddress
from web3 import HTTPProvider, Web3
from web3.middleware import ExtraDataToPOAMiddleware, SignAndSendRawMiddlewareBuilder
from web3.types import TxParams, Wei

########################################################################################
# EVMSetupTool
########################################################################################


class EVMSetupTool:
    """
    EVMSetupTool is a tool to setup a local EVM network for testing purposes. It deploys
    the required router and token contracts and provides a set of convenience actions.
    """

    default_gas = 65000
    gas_per_byte = 68
    zero_address = Web3.to_checksum_address(
        "0x0000000000000000000000000000000000000000"
    )
    headers = {"content-type": "application/json", "cache-control": "no-cache"}
    admin_key = "56289e99c94b6912bfc12adc093c9b51124f0dc54ac7a766b2bc5ccf558d8027"
    password = ""
    arb_password = "passphrase"
    arb_admin_key = "0xb6b15c8cb491557369f3c7d2c287b053eb229daa9c22138887752191c9520659"
    simulation_master = "0xEE4eaA642b992412F628fF4Cec1C96cf2Fd0eA4D"
    erc20rune = "0x3155BA85D5F96b2d030a4966AF206230e46849cb"  # mainnet, does not matter

    def __init__(self, chain, base_url):
        # setup web3 client
        self.chain = chain
        self.rpc_url = base_url
        self.web3 = Web3(HTTPProvider(self.rpc_url))
        self.web3.middleware_onion.inject(ExtraDataToPOAMiddleware, layer=0)
        admin_key = self.admin_key

        if self.chain == "ARB":
            admin_key = self.arb_admin_key

        # get admin account address
        self.account = self.web3.eth.account.from_key(admin_key)
        self.addr = self.account.address

        # setup admin account
        if self.chain == "BSC":
            # the BSC mock genesis pre-funds the admin and the simulation master
            pass
        elif self.chain != "ARB":  # geth creates a random first account so skip it
            # fund simulation account
            coinbase_addr = self.web3.eth.accounts[0]
            self.fund_account(
                coinbase_addr, self.simulation_master, int(2000e18)
            )  # 2k ETH
            if self.web3.eth.get_balance(self.addr) == 0:
                self.fund_account(coinbase_addr, self.addr, int(2000e18))  # 2k ETH
        else:
            # ARB: fund simulation master from admin account
            if self.web3.eth.get_balance(self.simulation_master) == 0:
                # Send 900 ETH (admin has 1000 ETH total in dev mode, leave buffer for gas)
                self.fund_account(self.addr, self.simulation_master, int(900e18))
            balance = self.web3.eth.get_balance(self.addr)
            print(f"{self.addr} balance: {balance}")
        # setup default account signing
        self.web3.eth.default_account = self.addr
        self.web3.middleware_onion.inject(
            SignAndSendRawMiddlewareBuilder.build(self.account), layer=0
        )
        # done if this is hardhat
        if self.web3.net.version == "31337":
            return
        balance = self.web3.eth.get_balance(self.addr)
        print(f"{self.addr} balance: {balance}")

    def gas_asset(self):
        if self.chain == "ETH":
            return "ETH.ETH"
        elif self.chain == "ARB":
            return "ARB.ETH"
        elif self.chain == "BSC":
            return "BSC.BNB"
        else:
            logging.fatal(f"unknown chain: {self.chain}")

    def fund_account(self, from_address, to_address, amount):
        print(f"funding account: {from_address} -> {to_address} {amount}")

        # For ARB, we need to sign and send raw transaction since accounts aren't unlocked
        if self.chain == "ARB":
            tx: TxParams = {
                "nonce": self.web3.eth.get_transaction_count(
                    Web3.to_checksum_address(from_address)
                ),
                "to": Web3.to_checksum_address(to_address),
                "value": amount,
                "gas": 2000000,  # ARB requires higher gas limit
                "gasPrice": 100000000,  # 0.1 gwei, matching smoke tests
                "chainId": 412346,
            }
            signed_tx = self.web3.eth.account.sign_transaction(tx, self.arb_admin_key)
            tx_hash = self.web3.eth.send_raw_transaction(signed_tx.raw_transaction)
        else:
            # ETH can use send_transaction since geth auto-unlocks accounts
            tx: TxParams = {
                "from": Web3.to_checksum_address(from_address),
                "to": Web3.to_checksum_address(to_address),
                "value": amount,
                "gas": self.calculate_gas(""),
            }
            tx_hash = self.web3.eth.send_transaction(tx)

        # wait for the transaction to be mined
        receipt = self.web3.eth.wait_for_transaction_receipt(tx_hash)
        print(f"fund account tx receipt: {receipt}")

    def calculate_gas(self, msg) -> Wei:
        return Wei(self.default_gas + self.gas_per_byte * len(msg))

    def deploy_init_contracts(self):
        if self.chain != "ARB":
            self.deploy_token()
        self.deploy_router()
        self.deploy_dex()

    def deploy_token(self):
        print("deploying token contract...")
        tx_hash = self.token_contract().constructor().transact()
        receipt = self.web3.eth.wait_for_transaction_receipt(tx_hash)
        print(f"Token Contract Address: {receipt.get('contractAddress')}")
        if receipt.get("status") != 1:
            raise Exception(f"failed: {receipt}")

    def deploy_router(self):
        print("deploying router contract...")
        router, args = self.router_contract()
        if self.chain != "ARB":
            tx_hash = router.constructor(*args).transact()
        else:
            tx_hash = self.send_router_tx_arb(router)
        receipt = self.web3.eth.wait_for_transaction_receipt(tx_hash)
        print(f"Router Contract Address: {receipt.get('contractAddress')}")
        if receipt.get("status") != 1:
            raise Exception(f"failed: {receipt}")

    def send_dex_tx_arb(self, dex):
        nonce = self.web3.eth.get_transaction_count(self.addr)
        transaction = dex.constructor().build_transaction(
            {
                "chainId": 412346,
                "gas": 36856379,
                "gasPrice": 100000001,
                "nonce": nonce,
            }
        )
        signed_txn = self.web3.eth.account.sign_transaction(
            transaction, self.arb_admin_key
        )
        return self.web3.eth.send_raw_transaction(signed_txn.raw_transaction)

    def send_router_tx_arb(self, router):
        nonce = self.web3.eth.get_transaction_count(self.addr)
        transaction = router.constructor().build_transaction(
            {
                "chainId": 412346,
                "gas": 32900000,
                "gasPrice": 100000001,
                "nonce": nonce,
            }
        )
        signed_txn = self.web3.eth.account.sign_transaction(
            transaction, self.arb_admin_key
        )
        return self.web3.eth.send_raw_transaction(signed_txn.raw_transaction)

    def deploy_dex(self):
        print("deploying dex contract...")
        dex, args = self.dex_contract()
        if self.chain != "ARB":
            tx_hash = dex.constructor(*args).transact()
        else:
            tx_hash = self.send_dex_tx_arb(dex)
        receipt = self.web3.eth.wait_for_transaction_receipt(tx_hash)
        print(f"Dex Contract Address: {receipt.get('contractAddress')}")

    # --------------------------------- helpers ---------------------------------

    def token_contract(self, address=None):
        with open(os.path.join(os.path.dirname(__file__), "token-abi.json")) as f:
            abi = json.load(f)
        with open(os.path.join(os.path.dirname(__file__), "token-bytecode.txt")) as f:
            bytecode = f.read()
        return self.web3.eth.contract(abi=abi, bytecode=bytecode, address=address)

    # NOTE: returns the router contract and the constructor args
    def router_contract(self, address=None):
        abi_file = "router-abi.json"
        bytecode_file = "router-bytecode.txt"
        args = []

        # if on eth the router constructor takes ERC20 RUNE token address
        if self.chain == "ETH":
            abi_file = "eth-" + abi_file
            bytecode_file = "eth-" + bytecode_file
            args = [self.erc20rune]
        # BSC deploys the repo's MAYAChain_Router 4.1 (chain/ethereum/contracts,
        # solc 0.8.13, optimizer 2000 runs), the router BSC mainnet will run
        elif self.chain == "BSC":
            abi_file = "maya-" + abi_file
            bytecode_file = "maya-" + bytecode_file

        # load abi and bytecode
        with open(os.path.join(os.path.dirname(__file__), abi_file), "r") as f:
            abi = json.load(f)
        with open(os.path.join(os.path.dirname(__file__), bytecode_file), "r") as f:
            bytecode = f.read()
        return self.web3.eth.contract(abi=abi, bytecode=bytecode, address=address), args

    def dex_contract(self, address=None):
        abi_file = "dexcontract-abi.json"
        bytecode_file = "dexcontract-bytecode.txt"
        args = []

        # load abi and bytecode
        with open(os.path.join(os.path.dirname(__file__), abi_file), "r") as f:
            abi = json.load(f)
        with open(os.path.join(os.path.dirname(__file__), bytecode_file), "r") as f:
            bytecode = f.read()
        return self.web3.eth.contract(abi=abi, bytecode=bytecode, address=address), args

    # --------------------------------- utility actions ---------------------------------

    @functools.lru_cache
    def get_vault_addr(self) -> ChecksumAddress:
        data = requests.get("http://localhost:1317/thorchain/inbound_addresses").json()
        for vault in data:
            if vault["chain"] == self.chain:
                return Web3.to_checksum_address(vault["address"])

        raise ValueError(f"could not find {self.chain} vault")

    @functools.lru_cache
    def get_router_addr(self) -> ChecksumAddress:
        data = requests.get("http://localhost:1317/thorchain/inbound_addresses").json()
        for vault in data:
            if vault["chain"] == self.chain:
                return Web3.to_checksum_address(vault["router"])

        raise ValueError(f"could not find {self.chain} router")

    def token_balance(self, args):
        if args.address is None:
            args.address = self.addr  # default to our address
        if args.token_address is None:
            raise ValueError("token-address is required")

        token = self.token_contract(
            address=Web3.to_checksum_address(args.token_address)
        )
        balance = token.functions.balanceOf(
            Web3.to_checksum_address(args.address)
        ).call()
        print(f"Token Balance: {balance}")

    def swap_in(self, args):
        if args.agg_address is None:
            raise ValueError("agg-address is required")
        if args.token_address is None:
            raise ValueError("token-address is required")

        # load aggregator contract - swapIn is not consistent across all aggregators
        with open(os.path.join(os.path.dirname(__file__), "aggregator-abi.json")) as f:
            abi = json.load(f)

        # create contract instance
        agg = self.web3.eth.contract(address=args.agg_address, abi=abi)

        # approve spending
        token = self.token_contract(
            address=Web3.to_checksum_address(args.token_address)
        )
        approve_tx_hash = token.functions.approve(
            agg.functions.tokenTransferProxy().call(), args.amount
        ).transact()
        approve_receipt = self.web3.eth.wait_for_transaction_receipt(approve_tx_hash)
        print(f"Approve Spending Receipt: {approve_receipt}")

        # swap in
        tx_hash = agg.functions.swapIn(
            Web3.to_checksum_address(self.get_router_addr()),
            Web3.to_checksum_address(self.get_vault_addr()),
            f"SWAP:THOR.RUNE:{args.thor_address}",
            Web3.to_checksum_address(args.token_address),
            args.amount,
            0,
            9999999999,
        ).transact()

        receipt = self.web3.eth.wait_for_transaction_receipt(tx_hash)
        print(f"Swap-In Receipt: {receipt}")

    def deposit(self, args):
        router, _ = self.router_contract(address=self.get_router_addr())
        memo = args.memo or f"ADD:{self.gas_asset()}:{args.thor_address}"
        if self.chain == "BSC":  # router 4.1 only has depositWithExpiry
            call = router.functions.depositWithExpiry(
                Web3.to_checksum_address(self.get_vault_addr()),
                self.zero_address,
                0,
                memo,
                int(time.time()) + 3600,
            )
        else:
            call = router.functions.deposit(
                Web3.to_checksum_address(self.get_vault_addr()),
                self.zero_address,
                0,
                memo,
            )
        tx_hash = call.transact({"value": Wei(args.amount)})
        receipt = self.web3.eth.wait_for_transaction_receipt(tx_hash)
        print(f"Deposit Receipt: {receipt}")

    def deposit_from_dex(self, args):
        dex, _ = self.dex_contract(address=args.dex_address)
        memo = args.memo or f"=:THOR.RUNE:{args.thor_address}"
        tx_hash = dex.functions.callDeposit(
            Web3.to_checksum_address(self.get_router_addr()),
            Web3.to_checksum_address(self.get_vault_addr()),
            self.zero_address,
            0,
            memo,
        ).transact({"value": Wei(args.amount)})
        receipt = self.web3.eth.wait_for_transaction_receipt(tx_hash)
        print(f"Deposit from DEX Receipt: {receipt}")

    def deposit_from_dex_with_logs(self, args):
        dex, _ = self.dex_contract(address=args.dex_address)
        memo = args.memo or f"=:THOR.RUNE:{args.thor_address}"
        tx_hash = dex.functions.callDepositWithLogs(
            Web3.to_checksum_address(self.get_router_addr()),
            Web3.to_checksum_address(self.get_vault_addr()),
            self.zero_address,
            0,
            memo,
        ).transact({"value": Wei(args.amount)})
        receipt = self.web3.eth.wait_for_transaction_receipt(tx_hash)
        print(f"Deposit from DEX Receipt: {receipt}")

    def deposit_token(self, args):
        if args.token_address is None:
            raise ValueError("token-address is required")
        if args.thor_address is None:
            raise ValueError("thor-address is required")

        router, _ = self.router_contract(address=self.get_router_addr())
        token = self.token_contract(
            address=Web3.to_checksum_address(args.token_address)
        )

        tx_hash = token.functions.approve(
            self.get_router_addr(), args.amount
        ).transact()
        receipt = self.web3.eth.wait_for_transaction_receipt(tx_hash)
        print(f"Approve Receipt: {receipt}")

        memo = (
            args.memo
            or f"ADD:{args.chain}.TKN-{args.token_address.upper()}:{args.thor_address}"
        )
        if self.chain == "BSC":  # router 4.1 only has depositWithExpiry
            call = router.functions.depositWithExpiry(
                self.get_vault_addr(),
                Web3.to_checksum_address(args.token_address),
                args.amount,
                memo,
                int(time.time()) + 3600,
            )
        else:
            call = router.functions.deposit(
                self.get_vault_addr(),
                Web3.to_checksum_address(args.token_address),
                args.amount,
                memo,
            )
        tx_hash = call.transact()
        receipt = self.web3.eth.wait_for_transaction_receipt(tx_hash)
        print(f"Deposit Receipt: {receipt}")

    def vault_allowance(self, args):
        if args.token_address is None:
            raise ValueError("token-address is required")

        router, _ = self.router_contract(address=self.get_router_addr())
        result = router.functions.vaultAllowance(
            self.get_vault_addr(),
            Web3.to_checksum_address(args.token_address),
        ).call()
        print(f"Vault Allowance Result: {result}")


########################################################################################
# Helpers
########################################################################################


def check_socket(host, port, max_retries=3, retry_delay=1):
    for attempt in range(max_retries):
        try:
            sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
            sock.settimeout(2)
            result = sock.connect_ex((host, port))
            sock.close()
            return result == 0
        except socket.gaierror:
            if attempt < max_retries - 1:
                time.sleep(retry_delay)
            else:
                raise


########################################################################################
# Main
########################################################################################


def main():
    # config
    default_rpc = {
        "AVAX": "http://avalanche:9650/ext/bc/C/rpc",
        "ETH": "http://ethereum:8545",
        "ARB": "http://arbitrum:8547",
        "BSC": "http://binance-smart:8545",
    }

    # parse args
    parser = argparse.ArgumentParser()
    parser.add_argument("--chain", help="chain name", choices=default_rpc.keys())
    parser.add_argument(
        "--action",
        help="action to perform",
        choices=[
            "deploy",
            "deposit",
            "deposit-from-dex",
            "deposit-from-dex-with-logs",
            "token-balance",
            "deposit-token",
            "vault-allowance",
            "swap-in",
        ],
    )

    # only used for extended commands
    parser.add_argument("--address", help="the address")
    parser.add_argument("--dex-address", help="the dex address")
    parser.add_argument("--token-address", help="the token address")
    parser.add_argument("--vault-address", help="the vault address")
    parser.add_argument("--agg-address", help="the aggregator address")
    parser.add_argument(
        "--thor-address",
        help="the memo",
        default="tthor1uuds8pd92qnnq0udw0rpg0szpgcslc9p8lluej",  # cat
    )
    parser.add_argument("--memo", help="the memo for the deposit call (default is add)")

    # defaults are scoped to other flags
    args, _ = parser.parse_known_args()
    parser.add_argument(
        "--amount",
        help="the amount",
        type=int,
        # 100k USD or 1 ETH
        default=int(1000e6 if args.action == "swap-in" else 1e18),
    )
    parser.add_argument("--rpc", help="rpc address", default=default_rpc[args.chain])
    args = parser.parse_args()

    # check that the port is open
    t = urlparse(args.rpc)
    for i in range(1, 30):
        if check_socket(t.hostname, t.port):
            time.sleep(1)
            break
        if i == 30:
            logging.error(f"{args.chain}: {t.hostname}:{t.port} not open")
            sys.exit(1)
        time.sleep(1)

    # run the action
    setup_tool = EVMSetupTool(args.chain, args.rpc)
    mux = {
        "deploy": setup_tool.deploy_init_contracts,
        "deposit": lambda: setup_tool.deposit(args),
        "deposit-from-dex": lambda: setup_tool.deposit_from_dex(args),
        "deposit-from-dex-with-logs": lambda: setup_tool.deposit_from_dex_with_logs(
            args
        ),
        "token-balance": lambda: setup_tool.token_balance(args),
        "deposit-token": lambda: setup_tool.deposit_token(args),
        "vault-allowance": lambda: setup_tool.vault_allowance(args),
        "swap-in": lambda: setup_tool.swap_in(args),
    }
    if args.action:
        mux[args.action]()


if __name__ == "__main__":
    main()
