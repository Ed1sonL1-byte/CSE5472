package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"github.com/crytic/medusa-geth/accounts/abi"
	"github.com/crytic/medusa-geth/common"
	"github.com/crytic/medusa-geth/crypto"
	"github.com/crytic/medusa/fuzzing/calls"
)

func walletSenderAllowed(sender common.Address) bool {
	return sender == actor || sender == common.HexToAddress("0x50000")
}

func walletTwoSenderScenario(fx *fixture) bool {
	return fx.ID == "sb_wallet04_confused_sign" || fx.ID == "sb_wallet02_refund_nosub" || fx.ID == "sb_auction_refund_dos" ||
		(fx.Spec != nil && fx.Spec.Senders == 2)
}

// specPayableCall reports a payable method of a file-loaded target.
func specPayableCall(fx *fixture, method abi.Method) bool {
	return fx.Spec != nil && fx.Spec.Payable && method.StateMutability == "payable"
}

func payableDepositScenario(fx *fixture) bool {
	return walletTwoSenderScenario(fx) || fx.ID == "sb_timelock_overflow" || fx.ID == "sb_timelock_funded_overflow" || fx.ID == "sb_tokensale_price_overflow" || fx.ID == "sb_simple_dao_reentry" ||
		(fx.Spec != nil && fx.Spec.Payable)
}

func readSequence(path string, fx *fixture) (calls.CallSequence, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) > 1<<20 {
		return nil, fmt.Errorf("native sequence exceeds 1 MiB")
	}
	var seq calls.CallSequence
	if err := json.Unmarshal(b, &seq); err != nil {
		return nil, fmt.Errorf("native CallSequence decode: %w", err)
	}
	if len(seq) < 1 || len(seq) > 5 {
		return nil, fmt.Errorf("native sequence must have 1..5 calls")
	}
	nonces := map[common.Address]uint64{}
	for i, element := range seq {
		if element == nil || element.Call == nil {
			return nil, fmt.Errorf("nil call at step %d", i)
		}
		msg := element.Call
		helperAddress := crypto.CreateAddress(deployer, 1)
		validTarget := msg.To != nil && (*msg.To == targetAddress || (fx.HelperContract != "" && *msg.To == helperAddress))
		if (walletTwoSenderScenario(fx) && !walletSenderAllowed(msg.From)) ||
			(!walletTwoSenderScenario(fx) && msg.From != actor) ||
			!validTarget {
			return nil, fmt.Errorf("step %d does not use the fixed fixture actor/deployment", i)
		}
		if msg.Value == nil || msg.Value.Sign() < 0 ||
			(!payableDepositScenario(fx) && msg.Value.Sign() != 0) ||
			msg.GasPrice == nil || msg.GasFeeCap == nil || msg.GasTipCap == nil {
			return nil, fmt.Errorf("step %d has unsupported value or missing native fee fields", i)
		}
		if !externalGasAccepted(fx, msg) {
			return nil, fmt.Errorf("step %d differs from the scenario gas/fee settings", i)
		}
		if msg.SkipNonceChecks || msg.SkipFromEOACheck || len(msg.AccessList) != 0 {
			return nil, fmt.Errorf("step %d has unsupported account checks/access list", i)
		}
		maxTimestampDelay := uint64(0)
		if fx.Spec != nil {
			maxTimestampDelay = fx.Spec.MaxTimestampDelay
		}
		if element.BlockNumberDelay != 0 || element.BlockTimestampDelay > maxTimestampDelay {
			return nil, fmt.Errorf("step %d has unsupported block delay", i)
		}
		expectedNonce := uint64(i)
		if walletTwoSenderScenario(fx) {
			expectedNonce = nonces[msg.From]
			nonces[msg.From]++
		}
		if msg.Nonce != expectedNonce {
			return nil, fmt.Errorf("step %d nonce must be %d", i, expectedNonce)
		}
		selectedABI := fx.ABI
		if fx.HelperContract != "" && *msg.To == helperAddress {
			selectedABI = fx.HelperABI
		}
		if msg.DataAbiValues != nil {
			if err := msg.DataAbiValues.Resolve(selectedABI); err != nil {
				return nil, fmt.Errorf("step %d ABI resolve: %w", i, err)
			}
			packed, err := msg.DataAbiValues.Pack()
			if err != nil {
				return nil, err
			}
			if !bytes.Equal(packed, msg.Data) {
				return nil, fmt.Errorf("step %d raw calldata conflicts with ABI metadata", i)
			}
		}
		method, err := selectedABI.MethodById(msg.Data)
		if err != nil || method == nil {
			return nil, fmt.Errorf("step %d has an unknown or short selector", i)
		}
		methodAllowed := fx.Allowed[method.Sig]
		if fx.HelperContract != "" && *msg.To == helperAddress {
			methodAllowed = method.Sig == "deposit()" || method.Sig == "attack(uint256)" ||
				(fx.Spec != nil && fx.Spec.Helper != nil && method.Sig == "configure()") ||
				(fx.ID == "sb_auction_refund_dos" && method.Sig == "placeBid()")
		}
		if !methodAllowed {
			return nil, fmt.Errorf("step %d is not an allowed fixture operation", i)
		}
		payable := method.Sig == "deposit()" || (fx.ID == "sb_simple_dao_reentry" && *msg.To == targetAddress && method.Sig == "donate(address)") || (fx.ID == "sb_auction_refund_dos" && (method.Sig == "bid()" || method.Sig == "placeBid()")) ||
			(fx.Spec != nil && *msg.To == targetAddress && specPayableCall(fx, *method))
		if msg.Value.Sign() != 0 && (!payableDepositScenario(fx) || !payable) {
			return nil, fmt.Errorf("step %d has a value on a nonpayable call", i)
		}
		values, err := method.Inputs.Unpack(msg.Data[4:])
		if err != nil {
			return nil, err
		}
		canonical, err := method.Inputs.Pack(values...)
		if err != nil || !bytes.Equal(canonical, msg.Data[4:]) {
			return nil, fmt.Errorf("step %d has noncanonical calldata", i)
		}
	}
	return seq, nil
}

func externalGasAccepted(fx *fixture, msg *calls.CallMessage) bool {
	if msg.GasPrice.Cmp(big.NewInt(1)) != 0 {
		return false
	}
	if fx.External {
		return msg.GasLimit == 4_000_000 && msg.GasFeeCap.Sign() == 0 && msg.GasTipCap.Sign() == 0
	}
	return msg.GasLimit == 12_500_000 && msg.GasFeeCap.Sign() == 0 && msg.GasTipCap.Sign() == 0
}

func writeSequence(path string, seq calls.CallSequence) (string, error) {
	b, digest, err := marshalSequence(seq)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, b, 0644); err != nil {
		return "", err
	}
	return digest, nil
}

func marshalSequence(seq calls.CallSequence) ([]byte, string, error) {
	b, err := json.MarshalIndent(seq, "", "  ")
	if err != nil {
		return nil, "", fmt.Errorf("native CallSequence encode: %w", err)
	}
	b = append(b, '\n')
	return b, sha256Hex(b), nil
}

func appendCandidate(seq calls.CallSequence, fx *fixture, decimal string) (calls.CallSequence, error) {
	if len(seq) < 1 || len(seq) > 3 {
		return nil, fmt.Errorf("candidate prefix must have 1..3 calls")
	}
	arg, ok := new(big.Int).SetString(decimal, 10)
	if !ok || arg.Sign() < 0 || arg.BitLen() > 256 || decimal == "" {
		return nil, fmt.Errorf("argument must be a decimal uint256")
	}
	for _, c := range decimal {
		if c < '0' || c > '9' {
			return nil, fmt.Errorf("argument must contain decimal digits only")
		}
	}
	last := seq[len(seq)-1]
	method, ok := fx.ABI.Methods[fx.Suffix]
	if !ok {
		return nil, fmt.Errorf("fixture lacks suffix")
	}
	data := &calls.CallMessageDataAbiValues{Method: &method, InputValues: []any{arg}}
	call := calls.NewCallMessageWithAbiValueData(last.Call.From, last.Call.To, last.Call.Nonce+1, big.NewInt(0), last.Call.GasLimit, new(big.Int).Set(last.Call.GasPrice), new(big.Int).Set(last.Call.GasFeeCap), new(big.Int).Set(last.Call.GasTipCap), data)
	return append(seq, calls.NewCallSequenceElement(nil, call, 0, 0)), nil
}

const v2MaxDynamicArrayLength = 3
const v2MaxBytesLength = 64

// typedABIInput is the answer-independent transport for one solver-produced
// ABI argument. Values are canonical scalar encodings; a dynamic array carries
// one value per element, while bytes and string carry one 0x-prefixed byte
// string. An empty array therefore has an empty Values list.
type typedABIInput struct {
	Type   string   `json:"type"`
	Values []string `json:"values"`
}

type suffixCallRequest struct {
	Signature       string          `json:"signature"`
	Selector        string          `json:"selector"`
	Argument        *string         `json:"argument"`
	Arguments       []string        `json:"arguments,omitempty"`
	Inputs          []typedABIInput `json:"inputs,omitempty"`
	Actor           string          `json:"actor"`
	Target          string          `json:"target"`
	Value           string          `json:"value"`
	ActualBlock     string          `json:"actual_block"`
	ActualTimestamp string          `json:"actual_timestamp"`
	TimestampDelay  uint64          `json:"timestamp_delay,omitempty"`
}

type suffixPlanRequest struct {
	Calls []suffixCallRequest `json:"calls"`
}

func appendSuffixCalls(seq calls.CallSequence, fx *fixture, request suffixPlanRequest) (calls.CallSequence, error) {
	if len(seq) < 1 || len(seq) > 3 || len(request.Calls) < 1 || len(request.Calls) > 2 || len(seq)+len(request.Calls) > 5 {
		return nil, fmt.Errorf("suffix requires a 1..3-call prefix, 1..2 new calls, and at most five total calls")
	}
	last := seq[len(seq)-1]
	for index, entry := range request.Calls {
		callSender := last.Call.From
		helperAddress := crypto.CreateAddress(deployer, 1)
		isHelperCall := fx.HelperContract != "" && strings.EqualFold(entry.Target, helperAddress.Hex())
		allowedSignature := fx.Allowed[entry.Signature]
		if isHelperCall {
			allowedSignature = entry.Signature == "deposit()" || entry.Signature == "attack(uint256)" ||
				(fx.Spec != nil && fx.Spec.Helper != nil && entry.Signature == "configure()") ||
				(fx.ID == "sb_auction_refund_dos" && entry.Signature == "placeBid()")
		}
		allowedTarget := strings.EqualFold(entry.Target, last.Call.To.Hex())
		if fx.HelperContract != "" {
			allowedTarget = isHelperCall || (fx.ID == "sb_auction_refund_dos" && strings.EqualFold(entry.Target, targetAddress.Hex()))
		}
		allowedPayable := fx.ID == "sb_tokensale_price_overflow" && entry.Signature == "buy(uint256)"
		if isHelperCall && entry.Signature == "deposit()" {
			allowedPayable = true
		}
		if fx.ID == "sb_auction_refund_dos" && (entry.Signature == "bid()" || entry.Signature == "placeBid()") {
			allowedPayable = true
		}
		if fx.Spec != nil && !isHelperCall {
			if payableMethod, ok := specMethodBySignature(fx.ABI, entry.Signature); ok && specPayableCall(fx, *payableMethod) {
				allowedPayable = true
			}
		}
		if walletTwoSenderScenario(fx) {
			callSender = common.HexToAddress(entry.Actor)
			if !walletSenderAllowed(callSender) || !strings.EqualFold(entry.Actor, callSender.Hex()) {
				return nil, fmt.Errorf("suffix call %d has an unregistered actor", index)
			}
		}
		value, valueOK := new(big.Int).SetString(entry.Value, 10)
		if !valueOK || value.Sign() < 0 || value.BitLen() > 256 ||
			(len(entry.Value) > 1 && entry.Value[0] == '0') ||
			(value.Sign() > 0 && !allowedPayable) ||
			!allowedSignature ||
			(!walletTwoSenderScenario(fx) && !strings.EqualFold(entry.Actor, last.Call.From.Hex())) ||
			!allowedTarget {
			return nil, fmt.Errorf("suffix call %d has an unsupported signature, actor, target, or value", index)
		}
		for _, context := range []string{entry.ActualBlock, entry.ActualTimestamp} {
			value, ok := new(big.Int).SetString(context, 10)
			if !ok || value.Sign() < 0 || value.BitLen() > 256 {
				return nil, fmt.Errorf("suffix call %d has invalid execution context", index)
			}
		}
		maxTimestampDelay := uint64(0)
		if fx.Spec != nil {
			maxTimestampDelay = fx.Spec.MaxTimestampDelay
		}
		if entry.TimestampDelay > maxTimestampDelay {
			return nil, fmt.Errorf("suffix call %d timestamp delay exceeds the declared capability", index)
		}
		if index > 0 && entry.ActualBlock != request.Calls[0].ActualBlock {
			return nil, fmt.Errorf("suffix block number differs despite fixed zero block-number delays")
		}
		methodName := strings.SplitN(entry.Signature, "(", 2)[0]
		selectedABI := fx.ABI
		if isHelperCall {
			selectedABI = fx.HelperABI
		}
		method, ok := selectedABI.Methods[methodName]
		if !ok || method.Sig != entry.Signature || !strings.EqualFold(entry.Selector, "0x"+hex.EncodeToString(method.ID)) {
			return nil, fmt.Errorf("suffix call %d method or selector differs from the ABI", index)
		}
		if fx.Spec != nil && !isHelperCall && specPayableCall(fx, method) {
			allowedPayable = true
		}
		values := []any{}
		if len(method.Inputs) == 0 {
			if entry.Argument != nil || len(entry.Arguments) != 0 || len(entry.Inputs) != 0 {
				return nil, fmt.Errorf("suffix call %d supplies an argument to a no-arg method", index)
			}
		} else if entry.Inputs != nil {
			if entry.Argument != nil || len(entry.Arguments) != 0 {
				return nil, fmt.Errorf("suffix call %d mixes typed and legacy arguments", index)
			}
			var parseErr error
			values, parseErr = parseTypedABIInputs(method, entry.Inputs)
			if parseErr != nil {
				return nil, fmt.Errorf("suffix call %d: %w", index, parseErr)
			}
		} else if len(method.Inputs) == 1 && method.Inputs[0].Type.String() == "uint256" {
			if entry.Argument == nil || *entry.Argument == "" {
				return nil, fmt.Errorf("suffix call %d lacks its uint256 argument", index)
			}
			for _, c := range *entry.Argument {
				if c < '0' || c > '9' {
					return nil, fmt.Errorf("suffix call %d argument is not decimal", index)
				}
			}
			arg, ok := new(big.Int).SetString(*entry.Argument, 10)
			if !ok || arg.Sign() < 0 || arg.BitLen() > 256 || (len(*entry.Argument) > 1 && (*entry.Argument)[0] == '0') {
				return nil, fmt.Errorf("suffix call %d argument is not canonical uint256", index)
			}
			values = append(values, arg)
		} else if len(method.Inputs) == 2 && method.Inputs[0].Type.String() == "uint256" && method.Inputs[1].Type.String() == "uint256" {
			if entry.Argument != nil || len(entry.Arguments) != 2 {
				return nil, fmt.Errorf("suffix call %d requires exactly two uint256 arguments", index)
			}
			for _, decimal := range entry.Arguments {
				if decimal == "" || (len(decimal) > 1 && decimal[0] == '0') {
					return nil, fmt.Errorf("suffix call %d has noncanonical uint256", index)
				}
				for _, c := range decimal {
					if c < '0' || c > '9' {
						return nil, fmt.Errorf("suffix call %d argument is not decimal", index)
					}
				}
				arg, ok := new(big.Int).SetString(decimal, 10)
				if !ok || arg.Sign() < 0 || arg.BitLen() > 256 {
					return nil, fmt.Errorf("suffix call %d argument is not uint256", index)
				}
				values = append(values, arg)
			}
		} else if fx.ID == "bec_batchoverflow" {
			if entry.Argument == nil || *entry.Argument == "" {
				return nil, fmt.Errorf("suffix call %d lacks its BEC uint256 argument", index)
			}
			for _, c := range *entry.Argument {
				if c < '0' || c > '9' {
					return nil, fmt.Errorf("suffix call %d BEC argument is not decimal", index)
				}
			}
			arg, ok := new(big.Int).SetString(*entry.Argument, 10)
			if !ok || arg.Sign() < 0 || arg.BitLen() > 256 || (len(*entry.Argument) > 1 && (*entry.Argument)[0] == '0') {
				return nil, fmt.Errorf("suffix call %d BEC argument is not canonical uint256", index)
			}
			becValues, becErr := externalInputValues(fx, entry.Signature, arg)
			if becErr != nil {
				return nil, becErr
			}
			values = becValues
		} else if entry.Argument == nil && len(entry.Arguments) == len(method.Inputs) && len(entry.Arguments) > 0 {
			for argIndex, decimalOrHex := range entry.Arguments {
				value, parseErr := parseStaticABIInput(method.Inputs[argIndex].Type, decimalOrHex)
				if parseErr != nil {
					return nil, fmt.Errorf("suffix call %d input %d: %w", index, argIndex, parseErr)
				}
				values = append(values, value)
			}
		} else {
			return nil, fmt.Errorf("suffix call %d has an unsupported ABI", index)
		}
		data := &calls.CallMessageDataAbiValues{Method: &method, InputValues: values}
		nextNonce := last.Call.Nonce + 1
		if walletTwoSenderScenario(fx) {
			nextNonce = 0
			for _, prior := range seq {
				if prior.Call.From == callSender {
					nextNonce++
				}
			}
		}
		callTarget := last.Call.To
		if isHelperCall {
			callTarget = &helperAddress
		} else if fx.ID == "sb_auction_refund_dos" {
			callTarget = &targetAddress
		}
		call := calls.NewCallMessageWithAbiValueData(callSender, callTarget, nextNonce,
			value, last.Call.GasLimit, new(big.Int).Set(last.Call.GasPrice),
			new(big.Int).Set(last.Call.GasFeeCap), new(big.Int).Set(last.Call.GasTipCap), data)
		if entry.Inputs != nil {
			packed, err := method.Inputs.Pack(values...)
			if err != nil {
				return nil, fmt.Errorf("suffix call %d typed calldata: %w", index, err)
			}
			raw := append(append([]byte(nil), method.ID...), packed...)
			call = calls.NewCallMessage(callSender, callTarget, nextNonce, value, last.Call.GasLimit,
				new(big.Int).Set(last.Call.GasPrice), new(big.Int).Set(last.Call.GasFeeCap),
				new(big.Int).Set(last.Call.GasTipCap), raw)
		}
		seq = append(seq, calls.NewCallSequenceElement(nil, call, 0, entry.TimestampDelay))
		last = seq[len(seq)-1]
	}
	return seq, nil
}

// parseStaticABIInput is the shared, type-checked path for fixed-size ABI
// arguments. Dynamic arrays and strings use parseDynamicABIInput.
func parseStaticABIInput(typ abi.Type, encoded string) (any, error) {
	kind := typ.String()
	if strings.HasPrefix(kind, "uint") {
		bits, err := strconv.Atoi(strings.TrimPrefix(kind, "uint"))
		if err != nil || bits < 8 || bits > 256 || bits%8 != 0 || encoded == "" || (len(encoded) > 1 && encoded[0] == '0') {
			return nil, fmt.Errorf("unsupported or noncanonical %s", kind)
		}
		for _, digit := range encoded {
			if digit < '0' || digit > '9' {
				return nil, fmt.Errorf("%s must be decimal", kind)
			}
		}
		value, ok := new(big.Int).SetString(encoded, 10)
		if !ok || value.BitLen() > bits {
			return nil, fmt.Errorf("%s out of range", kind)
		}
		if bits <= 64 {
			native := reflect.New(typ.GetType()).Elem()
			if native.Kind() < reflect.Uint || native.Kind() > reflect.Uint64 {
				return nil, fmt.Errorf("unsupported Go ABI representation for %s", kind)
			}
			native.SetUint(value.Uint64())
			return native.Interface(), nil
		}
		return value, nil
	}
	if strings.HasPrefix(kind, "int") {
		bits, err := strconv.Atoi(strings.TrimPrefix(kind, "int"))
		negative := strings.HasPrefix(encoded, "-")
		digits := encoded
		if negative {
			digits = strings.TrimPrefix(encoded, "-")
		}
		if err != nil || bits < 8 || bits > 256 || bits%8 != 0 || digits == "" ||
			(len(digits) > 1 && digits[0] == '0') || (negative && digits == "0") {
			return nil, fmt.Errorf("unsupported or noncanonical %s", kind)
		}
		for _, digit := range digits {
			if digit < '0' || digit > '9' {
				return nil, fmt.Errorf("%s must be decimal", kind)
			}
		}
		value, ok := new(big.Int).SetString(encoded, 10)
		limit := new(big.Int).Lsh(big.NewInt(1), uint(bits-1))
		minimum := new(big.Int).Neg(new(big.Int).Set(limit))
		maximum := new(big.Int).Sub(new(big.Int).Set(limit), big.NewInt(1))
		if !ok || value.Cmp(minimum) < 0 || value.Cmp(maximum) > 0 {
			return nil, fmt.Errorf("%s out of range", kind)
		}
		if bits <= 64 {
			native := reflect.New(typ.GetType()).Elem()
			if native.Kind() < reflect.Int || native.Kind() > reflect.Int64 {
				return nil, fmt.Errorf("unsupported Go ABI representation for %s", kind)
			}
			native.SetInt(value.Int64())
			return native.Interface(), nil
		}
		return value, nil
	}
	if kind == "address" {
		if len(encoded) != 42 || !strings.HasPrefix(encoded, "0x") {
			return nil, fmt.Errorf("address must be 20-byte hex")
		}
		decoded, err := hex.DecodeString(encoded[2:])
		if err != nil || len(decoded) != 20 {
			return nil, fmt.Errorf("invalid address hex")
		}
		return common.BytesToAddress(decoded), nil
	}
	if kind == "bytes32" {
		if len(encoded) != 66 || !strings.HasPrefix(encoded, "0x") {
			return nil, fmt.Errorf("bytes32 must be 32-byte hex")
		}
		decoded, err := hex.DecodeString(encoded[2:])
		if err != nil || len(decoded) != 32 {
			return nil, fmt.Errorf("invalid bytes32 hex")
		}
		var result [32]byte
		copy(result[:], decoded)
		return result, nil
	}
	if kind == "bool" && (encoded == "true" || encoded == "false") {
		return encoded == "true", nil
	}
	return nil, fmt.Errorf("unsupported static ABI type %s", kind)
}

// parseDynamicABIInput converts one bounded solver result into the exact Go
// value expected by geth's ABI packer. The bounds are frozen by V2_EXTENSION.
func parseDynamicABIInput(typ abi.Type, encoded []string) (any, error) {
	kind := typ.String()
	supportedArray := kind == "address[]" || kind == "uint256[]" || kind == "int256[]" || kind == "bytes32[]"
	if supportedArray {
		if len(encoded) > v2MaxDynamicArrayLength {
			return nil, fmt.Errorf("%s length %d exceeds Lmax=%d", kind, len(encoded), v2MaxDynamicArrayLength)
		}
		if typ.Elem == nil {
			return nil, fmt.Errorf("%s has no element type", kind)
		}
		result := reflect.MakeSlice(typ.GetType(), len(encoded), len(encoded))
		for index, raw := range encoded {
			value, err := parseStaticABIInput(*typ.Elem, raw)
			if err != nil {
				return nil, fmt.Errorf("%s element %d: %w", kind, index, err)
			}
			item := reflect.ValueOf(value)
			if !item.IsValid() || !item.Type().AssignableTo(result.Index(index).Type()) {
				return nil, fmt.Errorf("%s element %d has incompatible Go type", kind, index)
			}
			result.Index(index).Set(item)
		}
		return result.Interface(), nil
	}
	if kind == "bytes" || kind == "string" {
		if len(encoded) != 1 || !strings.HasPrefix(encoded[0], "0x") || len(encoded[0])%2 != 0 {
			return nil, fmt.Errorf("%s must carry one canonical 0x-prefixed byte string", kind)
		}
		decoded, err := hex.DecodeString(encoded[0][2:])
		if err != nil {
			return nil, fmt.Errorf("%s contains invalid hex", kind)
		}
		if len(decoded) > v2MaxBytesLength {
			return nil, fmt.Errorf("%s length %d exceeds Bmax=%d", kind, len(decoded), v2MaxBytesLength)
		}
		if kind == "string" {
			return string(decoded), nil
		}
		return decoded, nil
	}
	return nil, fmt.Errorf("unsupported dynamic ABI type %s", kind)
}

func parseTypedABIInputs(method abi.Method, inputs []typedABIInput) ([]any, error) {
	if len(inputs) != len(method.Inputs) {
		return nil, fmt.Errorf("%s needs %d typed inputs, got %d", method.Sig, len(method.Inputs), len(inputs))
	}
	values := make([]any, 0, len(inputs))
	for index, input := range method.Inputs {
		declared := inputs[index]
		if declared.Type != input.Type.String() {
			return nil, fmt.Errorf("input %d declares %s, ABI requires %s", index, declared.Type, input.Type.String())
		}
		var value any
		var err error
		if input.Type.T == abi.SliceTy || input.Type.T == abi.BytesTy || input.Type.T == abi.StringTy {
			value, err = parseDynamicABIInput(input.Type, declared.Values)
		} else if len(declared.Values) != 1 {
			err = fmt.Errorf("static %s needs exactly one value", input.Type.String())
		} else {
			value, err = parseStaticABIInput(input.Type, declared.Values[0])
		}
		if err != nil {
			return nil, fmt.Errorf("input %d: %w", index, err)
		}
		values = append(values, value)
	}
	return values, nil
}

func encodeSuffix(inputPath string, planPath string, outputPath string, fx *fixture) error {
	sequence, err := readSequence(inputPath, fx)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(planPath)
	if err != nil {
		return err
	}
	var request suffixPlanRequest
	if err := json.Unmarshal(data, &request); err != nil {
		return fmt.Errorf("suffix plan decode: %w", err)
	}
	sequence, err = appendSuffixCalls(sequence, fx, request)
	if err != nil {
		return err
	}
	_, err = writeSequence(outputPath, sequence)
	return err
}

func sequenceSummary(seq calls.CallSequence) map[string]any {
	steps := []map[string]any{}
	for _, element := range seq {
		steps = append(steps, map[string]any{"from": element.Call.From.Hex(), "to": element.Call.To.Hex(), "nonce": element.Call.Nonce, "value": element.Call.Value.String(), "calldata": "0x" + hex.EncodeToString(element.Call.Data), "block_number_delay": element.BlockNumberDelay, "block_timestamp_delay": element.BlockTimestampDelay})
	}
	h, _ := seq.Hash()
	return map[string]any{"schema_version": 1, "medusa_version": medusaVersion, "medusa_hash": h.Hex(), "steps": steps}
}

type batchCandidateRequest struct {
	Input    string `json:"input"`
	Output   string `json:"output"`
	Argument string `json:"argument"`
}

func encodeCandidateBatch(planPath string, outputPath string, fx *fixture) error {
	data, err := os.ReadFile(planPath)
	if err != nil {
		return err
	}
	var requests []batchCandidateRequest
	if err := json.Unmarshal(data, &requests); err != nil {
		return fmt.Errorf("candidate batch plan decode: %w", err)
	}
	if len(requests) < 1 || len(requests) > 256 {
		return fmt.Errorf("candidate batch must contain 1..256 entries")
	}
	seen := map[string]bool{}
	results := make([]map[string]any, 0, len(requests))
	for index, request := range requests {
		input, err := filepath.Abs(request.Input)
		if err != nil {
			return err
		}
		output, err := filepath.Abs(request.Output)
		if err != nil {
			return err
		}
		if seen[output] {
			return fmt.Errorf("duplicate batch output at index %d", index)
		}
		seen[output] = true
		if _, err := os.Stat(output); err == nil {
			return fmt.Errorf("batch output already exists: %s", output)
		}
		sequence, err := readSequence(input, fx)
		if err != nil {
			return fmt.Errorf("batch input %d: %w", index, err)
		}
		sequence, err = appendCandidate(sequence, fx, request.Argument)
		if err != nil {
			return fmt.Errorf("batch argument %d: %w", index, err)
		}
		digest, err := writeSequence(output, sequence)
		if err != nil {
			return err
		}
		results = append(results, map[string]any{
			"index": index, "input": input, "native_path": output,
			"native_sha256": digest, "argument": request.Argument,
			"summary": sequenceSummary(sequence),
		})
	}
	return writeJSON(outputPath, map[string]any{
		"schema_version": 1, "fixture": fx.ID, "entries": results,
	})
}
