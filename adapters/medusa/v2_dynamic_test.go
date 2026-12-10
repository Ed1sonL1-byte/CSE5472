package main

import (
	"fmt"
	"math/big"
	"path/filepath"
	"strings"
	"testing"

	"github.com/crytic/medusa-geth/accounts/abi"
	"github.com/crytic/medusa-geth/common"
	"github.com/crytic/medusa/fuzzing/calls"
)

func dynamicTestABI(t *testing.T) abi.ABI {
	t.Helper()
	contractABI, err := abi.JSON(strings.NewReader(`[
		{"type":"function","name":"prime","stateMutability":"nonpayable","inputs":[],"outputs":[]},
		{"type":"function","name":"flip","stateMutability":"nonpayable","inputs":[
			{"name":"addresses","type":"address[]"},
			{"name":"unsigneds","type":"uint256[]"},
			{"name":"signeds","type":"int256[]"},
			{"name":"words","type":"bytes32[]"},
			{"name":"blob","type":"bytes"},
			{"name":"text","type":"string"}
		],"outputs":[]}
	]`))
	if err != nil {
		t.Fatal(err)
	}
	return contractABI
}

func TestDynamicABIInputSupportsFrozenV2Types(t *testing.T) {
	word := "0x" + strings.Repeat("ab", 32)
	cases := []struct {
		kind   string
		values []string
	}{
		{"address[]", []string{actor.Hex(), other.Hex()}},
		{"uint256[]", []string{"0", new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1)).String()}},
		{"int256[]", []string{"-1", "0", "1"}},
		{"bytes32[]", []string{word}},
		{"bytes", []string{"0x0001ff"}},
		{"string", []string{"0x6869"}},
	}
	for _, item := range cases {
		t.Run(item.kind, func(t *testing.T) {
			typ, err := abi.NewType(item.kind, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			value, err := parseDynamicABIInput(typ, item.values)
			if err != nil {
				t.Fatal(err)
			}
			arguments := abi.Arguments{{Type: typ}}
			if _, err := arguments.Pack(value); err != nil {
				t.Fatalf("%s did not ABI-pack: %v", item.kind, err)
			}
		})
	}
}

func TestDynamicABIInputEnforcesFrozenBoundsAndCanonicalValues(t *testing.T) {
	tooLongArray := []string{actor.Hex(), other.Hex(), deployer.Hex(), common.HexToAddress("0x40000").Hex()}
	tooLongBytes := "0x" + strings.Repeat("00", 65)
	cases := []struct {
		kind   string
		values []string
	}{
		{"address[]", tooLongArray},
		{"uint256[]", []string{"01"}},
		{"int256[]", []string{"-0"}},
		{"bytes", []string{tooLongBytes}},
		{"bytes", []string{"0x", "0x01"}},
		{"string", []string{"not-hex"}},
		{"bool[]", []string{"true"}},
	}
	for _, item := range cases {
		t.Run(item.kind+fmt.Sprint(len(item.values)), func(t *testing.T) {
			typ, err := abi.NewType(item.kind, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := parseDynamicABIInput(typ, item.values); err == nil {
				t.Fatalf("accepted out-of-protocol %s values %v", item.kind, item.values)
			}
		})
	}
}

func TestTypedSpecInputsCarryEveryDynamicArgument(t *testing.T) {
	contractABI := dynamicTestABI(t)
	method := contractABI.Methods["flip"]
	inputs := []typedABIInput{
		{Type: "address[]", Values: []string{actor.Hex()}},
		{Type: "uint256[]", Values: []string{"7"}},
		{Type: "int256[]", Values: []string{"-3"}},
		{Type: "bytes32[]", Values: []string{"0x" + strings.Repeat("11", 32)}},
		{Type: "bytes", Values: []string{"0x0102"}},
		{Type: "string", Values: []string{"0x73656564"}},
	}
	values, err := specInputValues(method, nil, nil, inputs)
	if err != nil {
		t.Fatal(err)
	}
	if len(values) != len(method.Inputs) {
		t.Fatalf("got %d values for %d inputs", len(values), len(method.Inputs))
	}
	if _, err := method.Inputs.Pack(values...); err != nil {
		t.Fatalf("typed spec inputs did not ABI-pack: %v", err)
	}
	bad := append([]typedABIInput(nil), inputs...)
	bad[0].Type = "uint256[]"
	if _, err := specInputValues(method, nil, nil, bad); err == nil {
		t.Fatal("accepted a typed input whose declared type differs from the ABI")
	}
}

func TestTypedInputPresenceNeverFallsBackToLegacyDefaults(t *testing.T) {
	contractABI, err := abi.JSON(strings.NewReader(`[
		{"type":"function","name":"set","stateMutability":"nonpayable","inputs":[{"name":"who","type":"address"}],"outputs":[]}
	]`))
	if err != nil {
		t.Fatal(err)
	}
	method := contractABI.Methods["set"]
	fx := &fixture{ABI: contractABI, Allowed: map[string]bool{method.Sig: true}, Spec: &targetSpec{}}
	explicitEmpty := make([]typedABIInput, 0)
	if _, err := externalCalldataInputs(fx, method.Sig, nil, nil, explicitEmpty); err == nil {
		t.Fatal("explicit empty typed input row fell back to a legacy default address")
	}

	bec, err := loadExternalFixture("bec_batchoverflow")
	if err != nil {
		t.Fatal(err)
	}
	approve := bec.ABI.Methods["approve"]
	prefixCall := calls.NewCallMessageWithAbiValueData(actor, &targetAddress, 0, big.NewInt(0), 4_000_000,
		big.NewInt(1), big.NewInt(0), big.NewInt(0),
		&calls.CallMessageDataAbiValues{Method: &approve, InputValues: []any{other, big.NewInt(0)}})
	prefix := calls.CallSequence{calls.NewCallSequenceElement(nil, prefixCall, 0, 0)}
	batch := bec.ABI.Methods["batchTransfer"]
	legacyArgument := "7"
	_, err = appendSuffixCalls(prefix, bec, suffixPlanRequest{Calls: []suffixCallRequest{{
		Signature: batch.Sig, Selector: "0x" + fmt.Sprintf("%x", batch.ID), Argument: &legacyArgument,
		Inputs: explicitEmpty, Actor: actor.Hex(), Target: targetAddress.Hex(), Value: "0",
		ActualBlock: "1", ActualTimestamp: "1",
	}}})
	if err == nil {
		t.Fatal("explicit empty suffix inputs fell back to frozen Stage 1 BEC recipients")
	}
}

func TestBuiltInBECCanReplayTypedSolverInputsWithoutHardCodedRecipients(t *testing.T) {
	fx, err := loadExternalFixture("bec_batchoverflow")
	if err != nil {
		t.Fatal(err)
	}
	inputs := []typedABIInput{
		{Type: "address[]", Values: []string{deployer.Hex()}},
		{Type: "uint256", Values: []string{"7"}},
	}
	data, err := externalCalldataInputs(fx, "batchTransfer(address[],uint256)", nil, nil, inputs)
	if err != nil {
		t.Fatal(err)
	}
	method, err := fx.ABI.MethodById(data)
	if err != nil {
		t.Fatal(err)
	}
	values, err := method.Inputs.Unpack(data[4:])
	if err != nil {
		t.Fatal(err)
	}
	recipients := values[0].([]common.Address)
	if len(recipients) != 1 || recipients[0] != deployer || values[1].(*big.Int).Cmp(big.NewInt(7)) != 0 {
		t.Fatalf("typed BEC model changed during replay: %v", values)
	}
}

func TestDynamicStringSuffixRoundTripsArbitraryBytes(t *testing.T) {
	contractABI, err := abi.JSON(strings.NewReader(`[
		{"type":"function","name":"prime","stateMutability":"nonpayable","inputs":[],"outputs":[]},
		{"type":"function","name":"setText","stateMutability":"nonpayable","inputs":[{"name":"value","type":"string"}],"outputs":[]}
	]`))
	if err != nil {
		t.Fatal(err)
	}
	prime := contractABI.Methods["prime"]
	prefixCall := calls.NewCallMessageWithAbiValueData(actor, &targetAddress, 0, big.NewInt(0), 4_000_000,
		big.NewInt(1), big.NewInt(0), big.NewInt(0), &calls.CallMessageDataAbiValues{Method: &prime, InputValues: []any{}})
	prefix := calls.CallSequence{calls.NewCallSequenceElement(nil, prefixCall, 0, 0)}
	text := contractABI.Methods["setText"]
	fx := &fixture{ABI: contractABI, Allowed: map[string]bool{prime.Sig: true, text.Sig: true},
		Spec: &targetSpec{Senders: 1}, External: true}
	sequence, err := appendSuffixCalls(prefix, fx, suffixPlanRequest{Calls: []suffixCallRequest{{
		Signature: text.Sig, Selector: "0x" + fmt.Sprintf("%x", text.ID),
		Inputs: []typedABIInput{{Type: "string", Values: []string{"0xff00fe"}}},
		Actor:  actor.Hex(), Target: targetAddress.Hex(), Value: "0", ActualBlock: "1", ActualTimestamp: "1",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	want := append([]byte(nil), sequence[1].Call.Data...)
	path := filepath.Join(t.TempDir(), "non-utf8-string.native.json")
	if _, err := writeSequence(path, sequence); err != nil {
		t.Fatal(err)
	}
	roundTrip, err := readSequence(path, fx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(fmt.Sprintf("%x", roundTrip[1].Call.Data), fmt.Sprintf("%x", want)) {
		t.Fatal("native JSON round trip changed arbitrary Solidity string bytes")
	}
}

func TestAddressesNamedByCallIncludesDynamicArrayElements(t *testing.T) {
	contractABI, err := abi.JSON(strings.NewReader(`[
		{"type":"function","name":"batch","stateMutability":"nonpayable","inputs":[
			{"name":"owner","type":"address"},{"name":"recipients","type":"address[]"}
		],"outputs":[]}
	]`))
	if err != nil {
		t.Fatal(err)
	}
	data, err := contractABI.Pack("batch", deployer, []common.Address{actor, other})
	if err != nil {
		t.Fatal(err)
	}
	addresses, err := addressesNamedByCall(contractABI, data)
	if err != nil {
		t.Fatal(err)
	}
	if len(addresses) != 3 || addresses[0] != deployer || addresses[1] != actor || addresses[2] != other {
		t.Fatalf("dynamic recipient addresses were omitted: %v", addresses)
	}
}

func TestDynamicSuffixUsesTypedSolverOutputs(t *testing.T) {
	contractABI := dynamicTestABI(t)
	prime := contractABI.Methods["prime"]
	primeCall := calls.NewCallMessageWithAbiValueData(actor, &targetAddress, 0, big.NewInt(0), 4_000_000,
		big.NewInt(1), big.NewInt(0), big.NewInt(0),
		&calls.CallMessageDataAbiValues{Method: &prime, InputValues: []any{}})
	prefix := calls.CallSequence{calls.NewCallSequenceElement(nil, primeCall, 0, 0)}
	fx := &fixture{ABI: contractABI, Allowed: map[string]bool{prime.Sig: true, contractABI.Methods["flip"].Sig: true}, Spec: &targetSpec{}}
	method := contractABI.Methods["flip"]
	entry := suffixCallRequest{
		Signature: method.Sig, Selector: "0x" + fmt.Sprintf("%x", method.ID),
		Inputs: []typedABIInput{
			{Type: "address[]", Values: []string{other.Hex()}},
			{Type: "uint256[]", Values: []string{"9"}},
			{Type: "int256[]", Values: []string{"-2"}},
			{Type: "bytes32[]", Values: []string{"0x" + strings.Repeat("22", 32)}},
			{Type: "bytes", Values: []string{"0xaabb"}},
			{Type: "string", Values: []string{"0x7632"}},
		},
		Actor: actor.Hex(), Target: targetAddress.Hex(), Value: "0", ActualBlock: "2", ActualTimestamp: "2",
	}
	sequence, err := appendSuffixCalls(prefix, fx, suffixPlanRequest{Calls: []suffixCallRequest{entry}})
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := method.Inputs.Unpack(sequence[1].Call.Data[4:])
	if err != nil {
		t.Fatal(err)
	}
	addresses := decoded[0].([]common.Address)
	blob := decoded[4].([]byte)
	if len(addresses) != 1 || addresses[0] != other || fmt.Sprintf("%x", blob) != "aabb" || decoded[5].(string) != "v2" {
		t.Fatalf("dynamic suffix changed solver outputs: %v", decoded)
	}
}
