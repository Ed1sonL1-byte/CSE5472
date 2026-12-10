package main

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/crytic/medusa-geth/accounts/abi"
	"github.com/crytic/medusa-geth/common"
	"github.com/crytic/medusa-geth/core/tracing"
	gethTypes "github.com/crytic/medusa-geth/core/types"
	"github.com/crytic/medusa-geth/crypto"
	"github.com/crytic/medusa/chain"
)

var other = common.HexToAddress("0x50000")

const senderPayoutKey = "seedbridge.sender_payout_wei"

// senderPayoutMeter sums ETH the target paid to the fuzzer senders during one
// transaction. Medusa v1.5.1 routes only transaction, call-frame and opcode
// hooks, never balance-change hooks, so the meter follows CALL frames: a
// frame's entry value counts only when that frame finishes without reverting,
// and credits reach the parent only at a non-reverting exit. A SELFDESTRUCT
// in the target, or a frame whose parent is unknown, makes the transaction
// unsupported instead of guessing a payout.
type senderPayoutMeter struct {
	senders     []common.Address
	mutex       sync.Mutex
	frames      map[int]*payoutFrame
	credit      *big.Int
	framesSeen  bool
	unsupported string
}

type payoutFrame struct {
	from, to common.Address
	value    *big.Int
	credit   *big.Int
}

const opSelfDestruct = 0xff

func newSenderPayoutMeter(senders int) *senderPayoutMeter {
	meter := &senderPayoutMeter{senders: []common.Address{actor}, frames: map[int]*payoutFrame{}, credit: new(big.Int)}
	if senders > 1 {
		meter.senders = append(meter.senders, other)
	}
	return meter
}

func (meter *senderPayoutMeter) isSender(account common.Address) bool {
	for _, sender := range meter.senders {
		if sender == account {
			return true
		}
	}
	return false
}

func (meter *senderPayoutMeter) resetLocked() {
	meter.frames = map[int]*payoutFrame{}
	meter.credit = new(big.Int)
	meter.framesSeen = false
	meter.unsupported = ""
}

func (meter *senderPayoutMeter) hooks() *tracing.Hooks {
	return &tracing.Hooks{
		OnTxStart: func(_ *tracing.VMContext, _ *gethTypes.Transaction, _ common.Address) {
			meter.mutex.Lock()
			meter.resetLocked()
			meter.mutex.Unlock()
		},
		OnEnter: func(depth int, _ byte, from, to common.Address, _ []byte, _ uint64, value *big.Int) {
			meter.mutex.Lock()
			defer meter.mutex.Unlock()
			if depth == 0 {
				meter.resetLocked()
			}
			meter.framesSeen = true
			amount := new(big.Int)
			if value != nil {
				amount.Set(value)
			}
			meter.frames[depth] = &payoutFrame{from: from, to: to, value: amount, credit: new(big.Int)}
		},
		OnExit: func(depth int, _ []byte, _ uint64, _ error, reverted bool) {
			meter.mutex.Lock()
			defer meter.mutex.Unlock()
			frame := meter.frames[depth]
			if frame == nil {
				meter.unsupported = "exit without a matching frame"
				return
			}
			delete(meter.frames, depth)
			if reverted {
				return
			}
			if frame.from == targetAddress && meter.isSender(frame.to) {
				frame.credit.Add(frame.credit, frame.value)
			}
			switch {
			case depth == 0:
				meter.credit.Add(meter.credit, frame.credit)
			case meter.frames[depth-1] != nil:
				meter.frames[depth-1].credit.Add(meter.frames[depth-1].credit, frame.credit)
			default:
				meter.unsupported = "frame without a known parent"
			}
		},
		OnOpcode: func(_ uint64, op byte, _, _ uint64, scope tracing.OpContext, _ []byte, _ int, _ error) {
			if op != opSelfDestruct || scope.Address() != targetAddress {
				return
			}
			meter.mutex.Lock()
			meter.unsupported = "selfdestruct in the target"
			meter.mutex.Unlock()
		},
	}
}

// reading returns the metered credit, or an empty string when the transaction
// was not observed completely. The caller must treat that as an error.
func (meter *senderPayoutMeter) reading() string {
	meter.mutex.Lock()
	defer meter.mutex.Unlock()
	if !meter.framesSeen || meter.unsupported != "" || len(meter.frames) != 0 {
		return ""
	}
	return meter.credit.String()
}

func specSenderIndex(sender string, senders int) (int, error) {
	switch {
	case strings.EqualFold(sender, actor.Hex()):
		return 0, nil
	case senders > 1 && strings.EqualFold(sender, other.Hex()):
		return 1, nil
	}
	return 0, fmt.Errorf("generic call uses an unregistered sender %s", sender)
}

func ledgerNumber(ledger map[string]string, key string, fallback *big.Int) *big.Int {
	value := new(big.Int)
	if text, ok := ledger[key]; ok {
		if parsed, ok := new(big.Int).SetString(text, 10); ok && parsed.Sign() >= 0 {
			return parsed
		}
	}
	if fallback != nil {
		return new(big.Int).Set(fallback)
	}
	return value
}

// observeSpec evaluates the declared generic property. The ledger carries the
// observer's own running totals from the previous step of the same sequence;
// it is derived only from call results, balances and public getters.
func observeSpec(fx *fixture, testChain *chain.TestChain, step *stepRecord, ledger map[string]string) error {
	if step.Index > 0 && ledger == nil {
		return fmt.Errorf("generic observer prior ledger is missing")
	}
	next := make(map[string]string, len(ledger)+4)
	for key, value := range ledger {
		next[key] = value
	}
	before := testChain.State().IntermediateRoot(false)
	var holds bool
	var err error
	switch fx.Spec.Observer.Kind {
	case "payout_not_above_deposit":
		holds, err = observePayoutNotAboveDeposit(fx, testChain, step, next)
	case "mapping_sum_conservation":
		holds, err = observeMappingSumConservation(fx, testChain, step, next)
	case "success_once_per_block":
		holds, err = observeSuccessOncePerBlock(fx, step, next)
	case "storage_word_equals_deployer":
		holds, err = observeStorageEqualsDeployer(fx, testChain, step, next)
	case "helper_payout_not_above_deposit":
		holds, err = observeHelperPayoutNotAboveDeposit(fx, testChain, step, next)
	case "erc20_supply_conservation":
		holds, err = observeERC20SupplyConservation(fx, testChain, step, next)
	default:
		return fmt.Errorf("unsupported generic observer %q", fx.Spec.Observer.Kind)
	}
	if err != nil {
		return err
	}
	after := testChain.State().IntermediateRoot(false)
	if before != after || (step.StateRootBeforeObserver != "" && step.StateRootBeforeObserver != before.Hex()) {
		return fmt.Errorf("generic observer changed or mismatched the persistent state")
	}
	step.StateRootBeforeObserver, step.StateRootAfterObserver = before.Hex(), after.Hex()
	step.ObserverStateUnchanged = true
	step.Ledger = next
	goal := !holds
	step.PropertyHolds, step.Goal = &holds, &goal
	unchanged := true
	step.InvariantHolds = &unchanged
	return nil
}

// observePayoutNotAboveDeposit: for every sender, ETH the target credited to
// it must not exceed the ETH that sender paid in. The tracer credit is
// cross-checked against the target's own net outflow in the same call.
func observePayoutNotAboveDeposit(fx *fixture, testChain *chain.TestChain, step *stepRecord, ledger map[string]string) (bool, error) {
	caller, err := specSenderIndex(step.From, fx.Spec.Senders)
	if err != nil {
		return false, err
	}
	value, ok := new(big.Int).SetString(step.Value, 10)
	if !ok || value.Sign() < 0 {
		return false, fmt.Errorf("generic call value is invalid")
	}
	target := testChain.State().GetBalance(targetAddress).ToBig()
	targetBefore := ledgerNumber(ledger, "target", fx.ConstructorWei)
	payout := new(big.Int)
	if step.SenderPayoutWei != "" {
		if payout, ok = new(big.Int).SetString(step.SenderPayoutWei, 10); !ok || payout.Sign() < 0 {
			return false, fmt.Errorf("sender payout meter is invalid")
		}
	}
	if step.SenderPayoutWei == "" {
		return false, fmt.Errorf("sender payout meter was not recorded")
	}
	if !step.Success && (payout.Sign() != 0 || target.Cmp(targetBefore) != 0) {
		return false, fmt.Errorf("reverted call changed target funds")
	}
	outflow := new(big.Int).Add(value, targetBefore)
	outflow.Sub(outflow, target)
	if payout.Cmp(outflow) > 0 {
		return false, fmt.Errorf("sender credit %s exceeds the target's net outflow %s", payout, outflow)
	}
	deposits, paid := [2]*big.Int{big.NewInt(0), big.NewInt(0)}, [2]*big.Int{big.NewInt(0), big.NewInt(0)}
	for index := 0; index < fx.Spec.Senders; index++ {
		deposits[index] = ledgerNumber(ledger, "deposit:"+strconv.Itoa(index), nil)
		paid[index] = ledgerNumber(ledger, "payout:"+strconv.Itoa(index), nil)
	}
	if step.Success {
		deposits[caller].Add(deposits[caller], value)
	}
	paid[caller].Add(paid[caller], payout)
	ledger["target"] = target.String()
	for index := 0; index < fx.Spec.Senders; index++ {
		ledger["deposit:"+strconv.Itoa(index)] = deposits[index].String()
		ledger["payout:"+strconv.Itoa(index)] = paid[index].String()
	}
	holds := paid[0].Cmp(deposits[0]) <= 0 && paid[1].Cmp(deposits[1]) <= 0
	step.Observe = []any{deposits[0].String(), paid[0].String(), deposits[1].String(), paid[1].String(), target.String(), holds}
	var encoded bytes.Buffer
	for _, item := range [5]*big.Int{deposits[0], paid[0], deposits[1], paid[1], target} {
		encoded.Write(item.FillBytes(make([]byte, 32)))
	}
	step.StateDigest = sha256Hex(encoded.Bytes())
	return holds, nil
}

func addressesNamedByCall(contractABI abi.ABI, data []byte) ([]common.Address, error) {
	if len(data) < 4 {
		return nil, fmt.Errorf("calldata has no complete selector")
	}
	method, err := contractABI.MethodById(data)
	if err != nil || method == nil {
		return nil, fmt.Errorf("calldata selector is absent from the ABI")
	}
	values, err := method.Inputs.Unpack(data[4:])
	if err != nil {
		return nil, err
	}
	addresses := []common.Address{}
	for index, input := range method.Inputs {
		switch input.Type.String() {
		case "address":
			address, ok := values[index].(common.Address)
			if !ok {
				return nil, fmt.Errorf("ABI address has an incompatible Go type")
			}
			addresses = append(addresses, address)
		case "address[]":
			items, ok := values[index].([]common.Address)
			if !ok {
				return nil, fmt.Errorf("ABI address[] has an incompatible Go type")
			}
			addresses = append(addresses, items...)
		}
	}
	return addresses, nil
}

// mappingSlotValue reads one address => uint256 mapping entry of the target
// straight from public storage, without executing target bytecode.
func mappingSlotValue(testChain *chain.TestChain, address common.Address, slot uint64) *big.Int {
	position := big.NewInt(int64(slot))
	key := crypto.Keccak256Hash(common.LeftPadBytes(address.Bytes(), 32), position.FillBytes(make([]byte, 32)))
	return new(big.Int).SetBytes(testChain.State().GetState(targetAddress, key).Bytes())
}

// observeMappingSumConservation: a successful call must not increase the sum
// of one address => uint256 mapping over the senders and every address the
// call names. The mapping is read through a public getter or, when it has
// none, straight from its storage slot.
func observeMappingSumConservation(fx *fixture, testChain *chain.TestChain, step *stepRecord, ledger map[string]string) (bool, error) {
	var method *abi.Method
	if fx.Spec.Observer.Getter != "" {
		loaded, ok := specMethodBySignature(fx.ABI, fx.Spec.Observer.Getter)
		if !ok {
			return false, fmt.Errorf("external contract has no public %s getter", fx.Spec.Observer.Getter)
		}
		method = loaded
	}
	addresses := []common.Address{actor}
	if fx.Spec.Senders > 1 {
		addresses = append(addresses, other)
	}
	data, err := hex.DecodeString(strings.TrimPrefix(step.Calldata, "0x"))
	if err != nil {
		return false, fmt.Errorf("generic observer calldata is not hex: %w", err)
	}
	named, err := addressesNamedByCall(fx.ABI, data)
	if err != nil {
		return false, fmt.Errorf("generic observer cannot decode named addresses: %w", err)
	}
	addresses = append(addresses, named...)
	unique := make([]common.Address, 0, len(addresses))
	seen := map[common.Address]bool{}
	for _, address := range addresses {
		if !seen[address] {
			seen[address] = true
			unique = append(unique, address)
		}
	}
	before, after := big.NewInt(0), big.NewInt(0)
	current := make([]*big.Int, len(unique))
	for index, address := range unique {
		before.Add(before, ledgerNumber(ledger, "bal:"+address.Hex(), nil))
		balance := new(big.Int)
		if method != nil {
			values, err := readExternalAt(testChain, fx.ABI, targetAddress, method.Name, address)
			if err != nil || len(values) != 1 {
				return false, fmt.Errorf("generic getter %s(%s) failed: %v", fx.Spec.Observer.Getter, address.Hex(), err)
			}
			read, ok := values[0].(*big.Int)
			if !ok || read.Sign() < 0 || read.BitLen() > 256 {
				return false, fmt.Errorf("generic getter %s did not return uint256", fx.Spec.Observer.Getter)
			}
			balance = read
		} else {
			balance = mappingSlotValue(testChain, address, *fx.Spec.Observer.Slot)
		}
		current[index] = balance
		after.Add(after, balance)
	}
	if !step.Success && after.Cmp(before) != 0 {
		return false, fmt.Errorf("reverted call changed %s", fx.Spec.Observer.Getter)
	}
	for index, address := range unique {
		ledger["bal:"+address.Hex()] = current[index].String()
	}
	holds := after.Cmp(before) <= 0
	step.Observe = []any{before.String(), after.String(), len(unique), holds}
	var encoded bytes.Buffer
	for _, balance := range current {
		encoded.Write(balance.FillBytes(make([]byte, 32)))
	}
	step.StateDigest = sha256Hex(encoded.Bytes())
	return holds, nil
}

// observeSuccessOncePerBlock: the declared call may succeed at most once for a
// given block timestamp.
func observeSuccessOncePerBlock(fx *fixture, step *stepRecord, ledger map[string]string) (bool, error) {
	key := "wins:" + strconv.FormatUint(step.BlockTimestamp, 10)
	wins := ledgerNumber(ledger, key, nil)
	if step.Success && step.Signature == fx.Spec.Observer.Signature {
		wins.Add(wins, big.NewInt(1))
	}
	ledger[key] = wins.String()
	holds := wins.Cmp(big.NewInt(1)) <= 0
	step.Observe = []any{step.BlockTimestamp, wins.String(), holds}
	step.StateDigest = sha256Hex(wins.FillBytes(make([]byte, 32)))
	return holds, nil
}

// observeStorageEqualsDeployer: one public storage word stays the deployer
// address. The slot is the declared property, read with eth_getStorageAt.
func observeStorageEqualsDeployer(fx *fixture, testChain *chain.TestChain, step *stepRecord, ledger map[string]string) (bool, error) {
	if fx.Spec.Observer.Slot == nil {
		return false, fmt.Errorf("observer %s needs a slot", fx.Spec.Observer.Kind)
	}
	key := common.BigToHash(new(big.Int).SetUint64(*fx.Spec.Observer.Slot))
	word := testChain.State().GetState(targetAddress, key)
	owner := common.BytesToAddress(word.Bytes())
	previous := ledger["owner"]
	if !step.Success && previous != "" && !strings.EqualFold(previous, owner.Hex()) {
		return false, fmt.Errorf("reverted call changed storage slot %d", *fx.Spec.Observer.Slot)
	}
	ledger["owner"] = owner.Hex()
	holds := owner == deployer
	step.Observe = []any{owner.Hex(), deployer.Hex(), holds}
	step.StateDigest = sha256Hex(word.Bytes())
	return holds, nil
}

func readERC20Number(fx *fixture, testChain *chain.TestChain, name string, args ...any) (*big.Int, error) {
	values, err := readExternalAt(testChain, fx.ERC20ABI, fx.ERC20Address, name, args...)
	if err != nil || len(values) != 1 {
		return nil, fmt.Errorf("generic ERC20 %s getter failed: %v", name, err)
	}
	value, ok := values[0].(*big.Int)
	if !ok || value.Sign() < 0 || value.BitLen() > 256 {
		return nil, fmt.Errorf("generic ERC20 %s getter did not return uint256", name)
	}
	return value, nil
}

func erc20ObservedAddresses(fx *fixture, step *stepRecord, ledger map[string]string) ([]common.Address, error) {
	addresses := []common.Address{deployer, other, targetAddress, actor}
	data, err := hex.DecodeString(strings.TrimPrefix(step.Calldata, "0x"))
	if err != nil {
		return nil, fmt.Errorf("ERC20 observer calldata is not hex: %w", err)
	}
	named, err := addressesNamedByCall(fx.ABI, data)
	if err != nil {
		return nil, fmt.Errorf("ERC20 observer cannot decode named addresses: %w", err)
	}
	addresses = append(addresses, named...)
	const balancePrefix = "erc20:balance:"
	tracked := []string{}
	for key := range ledger {
		if strings.HasPrefix(key, balancePrefix) {
			tracked = append(tracked, strings.TrimPrefix(key, balancePrefix))
		}
	}
	sort.Strings(tracked)
	for _, encoded := range tracked {
		if !common.IsHexAddress(encoded) {
			return nil, fmt.Errorf("ERC20 observer ledger contains an invalid address")
		}
		addresses = append(addresses, common.HexToAddress(encoded))
	}
	unique := make([]common.Address, 0, len(addresses))
	seen := map[common.Address]bool{}
	for _, address := range addresses {
		if !seen[address] {
			seen[address] = true
			unique = append(unique, address)
		}
	}
	return unique, nil
}

// observeERC20SupplyConservation reads only the standard token's public ABI.
// The frozen setup mints S0 to the deployer and approves the target for S0;
// every other observed balance must result from a successful target call.
func observeERC20SupplyConservation(fx *fixture, testChain *chain.TestChain, step *stepRecord, ledger map[string]string) (bool, error) {
	if fx.ERC20Contract == "" || fx.ERC20TotalSupply == nil {
		return false, fmt.Errorf("ERC20 conservation observer has no token deployment")
	}
	if !bytes.Equal(testChain.State().GetCode(fx.ERC20Address), fx.ERC20Runtime) {
		return false, fmt.Errorf("generic ERC20 runtime changed")
	}
	totalSupply, err := readERC20Number(fx, testChain, "totalSupply")
	if err != nil {
		return false, err
	}
	allowance, err := readERC20Number(fx, testChain, "allowance", deployer, targetAddress)
	if err != nil {
		return false, err
	}
	addresses, err := erc20ObservedAddresses(fx, step, ledger)
	if err != nil {
		return false, err
	}
	balances := make(map[common.Address]*big.Int, len(addresses))
	sum := new(big.Int)
	for _, address := range addresses {
		balance, readErr := readERC20Number(fx, testChain, "balanceOf", address)
		if readErr != nil {
			return false, readErr
		}
		balances[address] = balance
		sum.Add(sum, balance)
	}
	if !step.Success {
		priorSupply := ledgerNumber(ledger, "erc20:supply", fx.ERC20TotalSupply)
		priorAllowance := ledgerNumber(ledger, "erc20:allowance", fx.ERC20TotalSupply)
		if totalSupply.Cmp(priorSupply) != 0 || allowance.Cmp(priorAllowance) != 0 {
			return false, fmt.Errorf("reverted target call changed ERC20 supply or allowance")
		}
		for _, address := range addresses {
			initial := new(big.Int)
			if address == deployer {
				initial.Set(fx.ERC20TotalSupply)
			}
			prior := ledgerNumber(ledger, "erc20:balance:"+address.Hex(), initial)
			if balances[address].Cmp(prior) != 0 {
				return false, fmt.Errorf("reverted target call changed ERC20 balance of %s", address.Hex())
			}
		}
	}
	ledger["erc20:supply"] = totalSupply.String()
	ledger["erc20:allowance"] = allowance.String()
	for _, address := range addresses {
		ledger["erc20:balance:"+address.Hex()] = balances[address].String()
	}
	holds := totalSupply.Cmp(fx.ERC20TotalSupply) == 0 && sum.Cmp(totalSupply) <= 0 && allowance.Cmp(totalSupply) <= 0
	step.Observe = []any{
		totalSupply.String(), balances[deployer].String(), balances[other].String(),
		balances[targetAddress].String(), balances[actor].String(), allowance.String(), holds,
	}
	var encoded bytes.Buffer
	encoded.Write(totalSupply.FillBytes(make([]byte, 32)))
	for _, address := range addresses {
		encoded.Write(common.LeftPadBytes(address.Bytes(), 32))
		encoded.Write(balances[address].FillBytes(make([]byte, 32)))
	}
	encoded.Write(allowance.FillBytes(make([]byte, 32)))
	step.StateDigest = sha256Hex(encoded.Bytes())
	return holds, nil
}

// observeHelperPayoutNotAboveDeposit: ETH held by the reentering test actor,
// beyond value sent straight to that actor, never exceeds the ETH it deposited
// through deposit(). The actor's own donated() getter is the cross-check.
func observeHelperPayoutNotAboveDeposit(fx *fixture, testChain *chain.TestChain, step *stepRecord, ledger map[string]string) (bool, error) {
	if fx.HelperContract == "" {
		return false, fmt.Errorf("helper payout observer has no helper deployment")
	}
	helper := crypto.CreateAddress(deployer, 1)
	values, err := readExternalAt(testChain, fx.HelperABI, helper, "donated")
	if err != nil || len(values) != 1 {
		return false, fmt.Errorf("helper donated() failed: %v", err)
	}
	donated, ok := values[0].(*big.Int)
	if !ok || donated.Sign() < 0 || donated.BitLen() > 256 {
		return false, fmt.Errorf("helper donated() did not return uint256")
	}
	value, ok := new(big.Int).SetString(step.Value, 10)
	if !ok || value.Sign() < 0 {
		return false, fmt.Errorf("helper call value is invalid")
	}
	credited := ledgerNumber(ledger, "credited", nil)
	direct := ledgerNumber(ledger, "direct", nil)
	if step.Success && strings.EqualFold(step.To, helper.Hex()) && step.Signature == "deposit()" {
		credited = new(big.Int).Add(credited, value)
	} else if step.Success && strings.EqualFold(step.To, helper.Hex()) && value.Sign() > 0 {
		direct = new(big.Int).Add(direct, value)
	}
	if donated.Cmp(credited) != 0 {
		return false, fmt.Errorf("helper donated %s differs from executed deposits %s", donated, credited)
	}
	helperBalance := testChain.State().GetBalance(helper).ToBig()
	if helperBalance.Cmp(direct) < 0 {
		return false, fmt.Errorf("helper balance %s is below direct funding %s", helperBalance, direct)
	}
	payout := new(big.Int).Sub(helperBalance, direct)
	ledger["credited"] = credited.String()
	ledger["direct"] = direct.String()
	holds := payout.Cmp(credited) <= 0
	step.Observe = []any{credited.String(), payout.String(), helperBalance.String(), donated.String(), holds}
	var encoded bytes.Buffer
	for _, item := range []*big.Int{credited, payout, helperBalance, donated} {
		encoded.Write(item.FillBytes(make([]byte, 32)))
	}
	step.StateDigest = sha256Hex(encoded.Bytes())
	return holds, nil
}
