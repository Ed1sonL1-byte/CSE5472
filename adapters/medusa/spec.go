package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"

	"github.com/crytic/medusa-geth/accounts/abi"
	"github.com/crytic/medusa-geth/common"
	gethTypes "github.com/crytic/medusa-geth/core/types"
	"github.com/crytic/medusa-geth/crypto"
	"github.com/crytic/medusa/chain"
	"github.com/crytic/medusa/fuzzing/calls"
)

// targetSpec loads one external target from a JSON file instead of the
// hand-written externalTargets table. It names an unchanged source file, a
// pinned installed compiler, a declared call set and a declared observer, so a
// new cohort does not need a Go change per contract.
type targetSpec struct {
	ID                string         `json:"id"`
	SourcePath        string         `json:"source_path"`
	SourceSHA256      string         `json:"source_sha256"`
	SourceKey         string         `json:"source_key"`
	Contract          string         `json:"contract"`
	Solc              string         `json:"solc"`
	EVMVersion        string         `json:"evm_version"`
	InitSHA256        string         `json:"init_sha256"`
	RuntimeSHA256     string         `json:"runtime_sha256"`
	Allowed           []string       `json:"allowed"`
	Senders           int            `json:"senders"`
	Payable           bool           `json:"payable"`
	TargetBalanceWei  string         `json:"target_balance_wei,omitempty"`
	ConstructorArgs   map[string]any `json:"constructor_args,omitempty"`
	WarmupPrefixOnly  []string       `json:"warmup_prefix_only,omitempty"`
	MaxTimestampDelay uint64         `json:"max_timestamp_delay,omitempty"`
	Observer          observerSpec   `json:"observer"`
	Helper            *helperSpec    `json:"helper,omitempty"`
	ERC20             *erc20Spec     `json:"erc20,omitempty"`
}

type observerSpec struct {
	Kind      string  `json:"kind"`
	Getter    string  `json:"getter,omitempty"`
	Slot      *uint64 `json:"slot,omitempty"`
	Signature string  `json:"signature,omitempty"`
}

// helperSpec is an optional test actor compiled beside the unchanged target.
// reentering_depositor forwards Deposit and reenters Collect once. It does
// not name an amount, a minimum balance, or any other case answer.
type helperSpec struct {
	Kind          string `json:"kind"`
	Contract      string `json:"contract"`
	SourcePath    string `json:"source_path"`
	SourceKey     string `json:"source_key"`
	SourceSHA256  string `json:"source_sha256"`
	Solc          string `json:"solc"`
	EVMVersion    string `json:"evm_version"`
	InitSHA256    string `json:"init_sha256"`
	RuntimeSHA256 string `json:"runtime_sha256"`
}

// erc20Spec pins one standard, separately deployed ERC20 and its complete
// initial state. The frozen v2 protocol fixes TotalSupply to 1e24 and permits
// only a standard approve(target, TotalSupply) setup transaction.
type erc20Spec struct {
	Contract      string `json:"contract"`
	SourcePath    string `json:"source_path"`
	SourceKey     string `json:"source_key"`
	SourceSHA256  string `json:"source_sha256"`
	Solc          string `json:"solc"`
	EVMVersion    string `json:"evm_version"`
	InitSHA256    string `json:"init_sha256"`
	RuntimeSHA256 string `json:"runtime_sha256"`
	Address       string `json:"address"`
	TotalSupply   string `json:"total_supply"`
	ApproveTarget bool   `json:"approve_target"`
}

var specObserverKinds = map[string]bool{
	"payout_not_above_deposit":        true,
	"mapping_sum_conservation":        true,
	"success_once_per_block":          true,
	"storage_word_equals_deployer":    true,
	"helper_payout_not_above_deposit": true,
	"erc20_supply_conservation":       true,
}

var specEVMVersions = map[string]bool{
	"homestead": true, "tangerineWhistle": true, "spuriousDragon": true, "byzantium": true,
	"constantinople": true, "petersburg": true, "istanbul": true, "berlin": true, "london": true,
	"paris": true, "shanghai": true,
}

var specSolcPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
var specIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{2,47}$`)

func loadSpecFixture(path string) (*fixture, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var spec targetSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return nil, fmt.Errorf("target specification decode: %w", err)
	}
	if !specIDPattern.MatchString(spec.ID) || externalScenario(spec.ID) {
		return nil, fmt.Errorf("target specification id %q is missing or already names a built-in scenario", spec.ID)
	}
	if !specSolcPattern.MatchString(spec.Solc) || !specEVMVersions[spec.EVMVersion] {
		return nil, fmt.Errorf("target specification %s has an unsupported compiler request", spec.ID)
	}
	if !specObserverKinds[spec.Observer.Kind] {
		return nil, fmt.Errorf("target specification %s has an unsupported observer %q", spec.ID, spec.Observer.Kind)
	}
	if spec.Senders < 1 || spec.Senders > 2 {
		return nil, fmt.Errorf("target specification %s must declare one or two senders", spec.ID)
	}
	if spec.MaxTimestampDelay > 86400 {
		return nil, fmt.Errorf("target specification %s timestamp delay exceeds one day", spec.ID)
	}
	if spec.SourcePath == "" || spec.SourceSHA256 == "" || spec.SourceKey == "" || spec.Contract == "" ||
		spec.InitSHA256 == "" || spec.RuntimeSHA256 == "" || len(spec.Allowed) == 0 {
		return nil, fmt.Errorf("target specification %s lacks a required field", spec.ID)
	}
	if !strings.HasSuffix(spec.SourceKey, filepath.Base(spec.SourcePath)) {
		return nil, fmt.Errorf("target specification %s source key does not end with the source file name", spec.ID)
	}
	for _, digest := range []string{spec.SourceSHA256, spec.InitSHA256, spec.RuntimeSHA256} {
		if len(digest) != 64 {
			return nil, fmt.Errorf("target specification %s has a malformed SHA-256", spec.ID)
		}
	}
	for _, prefixOnly := range spec.WarmupPrefixOnly {
		if !containsString(spec.Allowed, prefixOnly) {
			return nil, fmt.Errorf("target specification %s restricts warmup to a call outside the declared set", spec.ID)
		}
	}
	root, err := repositoryRoot()
	if err != nil {
		return nil, err
	}
	absolute, err := filepath.Abs(filepath.Join(root, spec.SourcePath))
	if err != nil {
		return nil, err
	}
	within, err := filepath.Rel(root, absolute)
	if err != nil || within == ".." || strings.HasPrefix(within, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("target specification source must stay inside the repository")
	}
	source, err := os.ReadFile(absolute)
	if err != nil {
		return nil, err
	}
	if sha256Hex(source) != spec.SourceSHA256 {
		return nil, fmt.Errorf("pinned external source hash changed: %s", spec.SourcePath)
	}
	compiled, build, err := compileSpec(spec, source)
	if err != nil {
		return nil, err
	}
	if sha256Hex(compiled.Init) != spec.InitSHA256 || sha256Hex(compiled.Runtime) != spec.RuntimeSHA256 {
		return nil, fmt.Errorf("external bytecode hash changed for %s", spec.ID)
	}
	allowed := map[string]bool{}
	for _, signature := range spec.Allowed {
		if _, ok := specMethodBySignature(compiled.ABI, signature); !ok {
			return nil, fmt.Errorf("external contract %s has no declared call %s", spec.Contract, signature)
		}
		allowed[signature] = true
	}
	if spec.Observer.Kind == "mapping_sum_conservation" {
		// Exactly one of a public getter or a raw mapping slot is read. A raw
		// slot is public on-chain storage; its index must be verified against
		// the compiler's storage layout before it is declared.
		if (spec.Observer.Getter == "") == (spec.Observer.Slot == nil) {
			return nil, fmt.Errorf("observer %s needs either a getter or a slot", spec.Observer.Kind)
		}
		if spec.Observer.Getter != "" {
			// The geth ABI keys Methods by name, so match on the canonical
			// signature the way the hand-written targets do.
			method, ok := specMethodBySignature(compiled.ABI, spec.Observer.Getter)
			if !ok || len(method.Inputs) != 1 || method.Inputs[0].Type.String() != "address" ||
				len(method.Outputs) != 1 || method.Outputs[0].Type.String() != "uint256" {
				return nil, fmt.Errorf("observer %s needs a public (address) => uint256 getter", spec.Observer.Kind)
			}
		}
	}
	if len(spec.ConstructorArgs) != len(compiled.ABI.Constructor.Inputs) {
		return nil, fmt.Errorf("target specification %s must declare every constructor argument of %s", spec.ID, spec.Contract)
	}
	if spec.Observer.Kind == "success_once_per_block" && !allowed[spec.Observer.Signature] {
		return nil, fmt.Errorf("observer %s must name one of the declared calls", spec.Observer.Kind)
	}
	if spec.Observer.Kind == "storage_word_equals_deployer" && (spec.Observer.Slot == nil || spec.Observer.Getter != "") {
		return nil, fmt.Errorf("observer %s needs one storage slot and no getter", spec.Observer.Kind)
	}
	if spec.Observer.Kind == "helper_payout_not_above_deposit" && (spec.Helper == nil || spec.Helper.Kind != "reentering_depositor") {
		return nil, fmt.Errorf("observer %s needs a reentering_depositor helper", spec.Observer.Kind)
	}
	if spec.Helper != nil && spec.Observer.Kind != "helper_payout_not_above_deposit" {
		return nil, fmt.Errorf("target specification %s declares a helper its observer does not use", spec.ID)
	}
	if spec.Helper != nil && spec.ERC20 != nil {
		return nil, fmt.Errorf("target specification %s cannot combine a helper and the generic ERC20", spec.ID)
	}
	if spec.Observer.Kind == "erc20_supply_conservation" && spec.ERC20 == nil {
		return nil, fmt.Errorf("observer %s needs a generic ERC20 deployment", spec.Observer.Kind)
	}
	targetBalance := new(big.Int)
	var forceInit []byte
	var forceABI abi.ABI
	var forcePath string
	if spec.TargetBalanceWei != "" {
		parsed, ok := new(big.Int).SetString(spec.TargetBalanceWei, 10)
		if !ok || parsed.Sign() <= 0 {
			return nil, fmt.Errorf("invalid pinned target balance for %s", spec.ID)
		}
		targetBalance = parsed
		forceInit, forceABI, forcePath, err = loadForceSend(root)
		if err != nil {
			return nil, err
		}
	}
	fx := &fixture{
		ID: spec.ID, Contract: spec.Contract, Suffix: "run", Safety: true, PropertyID: spec.Observer.Kind,
		External: true, RevertedExpected: "none", Root: root, Project: filepath.Dir(absolute), SourcePath: absolute,
		ABI: compiled.ABI, ArtifactABI: compiled.ABIJSON, Init: compiled.Init, Runtime: compiled.Runtime,
		Allowed: allowed, ConstructorArgs: spec.ConstructorArgs, ConstructorWei: targetBalance, Spec: &spec,
		ForceSendInit: forceInit, ForceSendABI: forceABI, ForceSendSourcePath: forcePath,
	}
	if len(forceInit) > 0 {
		build.ForceSendInitSHA256 = sha256Hex(forceInit)
	}
	if spec.Helper != nil {
		if err := attachSpecHelper(fx, root, spec.Helper); err != nil {
			return nil, err
		}
	}
	if spec.ERC20 != nil {
		if err := attachSpecERC20(fx, root, spec.ERC20); err != nil {
			return nil, err
		}
	}
	fx.Build = build
	return fx, nil
}

// attachSpecHelper compiles the pinned test actor and checks its bytecode.
// The helper is a second deployment; it is not written into the target source.
func attachSpecHelper(fx *fixture, root string, helper *helperSpec) error {
	if helper.Kind != "reentering_depositor" || helper.Contract != "ReenteringDepositor" {
		return fmt.Errorf("target specification %s has an unsupported helper", fx.ID)
	}
	if !specSolcPattern.MatchString(helper.Solc) || !specEVMVersions[helper.EVMVersion] {
		return fmt.Errorf("target specification %s helper has an unsupported compiler request", fx.ID)
	}
	if helper.SourcePath == "" || helper.SourceKey == "" || len(helper.SourceSHA256) != 64 ||
		len(helper.InitSHA256) != 64 || len(helper.RuntimeSHA256) != 64 {
		return fmt.Errorf("target specification %s helper lacks a required field", fx.ID)
	}
	if !strings.HasSuffix(helper.SourceKey, filepath.Base(helper.SourcePath)) {
		return fmt.Errorf("target specification %s helper source key does not end with the source file name", fx.ID)
	}
	absolute, err := filepath.Abs(filepath.Join(root, helper.SourcePath))
	if err != nil {
		return err
	}
	within, err := filepath.Rel(root, absolute)
	if err != nil || within == ".." || strings.HasPrefix(within, ".."+string(filepath.Separator)) {
		return fmt.Errorf("target specification helper source must stay inside the repository")
	}
	source, err := os.ReadFile(absolute)
	if err != nil {
		return err
	}
	if sha256Hex(source) != helper.SourceSHA256 {
		return fmt.Errorf("pinned helper source hash changed: %s", helper.SourcePath)
	}
	compiled, _, _, err := compileStandardJSON(helper.Solc, helper.EVMVersion, helper.SourceKey, source, helper.Contract)
	if err != nil {
		return err
	}
	if sha256Hex(compiled.Init) != helper.InitSHA256 || sha256Hex(compiled.Runtime) != helper.RuntimeSHA256 {
		return fmt.Errorf("helper bytecode hash changed for %s", fx.ID)
	}
	if _, ok := specMethodBySignature(compiled.ABI, "configure()"); !ok {
		return fmt.Errorf("helper %s has no configure()", helper.Contract)
	}
	if _, ok := specMethodBySignature(compiled.ABI, "deposit()"); !ok {
		return fmt.Errorf("helper %s has no deposit()", helper.Contract)
	}
	if _, ok := specMethodBySignature(compiled.ABI, "attack(uint256)"); !ok {
		return fmt.Errorf("helper %s has no attack(uint256)", helper.Contract)
	}
	fx.HelperSourcePath = absolute
	fx.HelperContract = helper.Contract
	fx.HelperABI, fx.HelperABIJSON = compiled.ABI, compiled.ABIJSON
	fx.HelperInit, fx.HelperRuntime = compiled.Init, compiled.Runtime
	return nil
}

const frozenV2ERC20TotalSupply = "1000000000000000000000000"

func attachSpecERC20(fx *fixture, root string, token *erc20Spec) error {
	canonical := filepath.Join("adapters", "medusa", "support", "v2", "SeedBridgeERC20.sol")
	if token.Contract != "SeedBridgeERC20" || filepath.Clean(token.SourcePath) != filepath.Clean(canonical) {
		return fmt.Errorf("target specification %s must use the standard SeedBridgeERC20 source", fx.ID)
	}
	if !specSolcPattern.MatchString(token.Solc) || !specEVMVersions[token.EVMVersion] {
		return fmt.Errorf("target specification %s ERC20 has an unsupported compiler request", fx.ID)
	}
	if token.SourceKey == "" || len(token.SourceSHA256) != 64 || len(token.InitSHA256) != 64 || len(token.RuntimeSHA256) != 64 ||
		!strings.HasSuffix(token.SourceKey, filepath.Base(token.SourcePath)) {
		return fmt.Errorf("target specification %s ERC20 lacks a required field", fx.ID)
	}
	if token.TotalSupply != frozenV2ERC20TotalSupply || !token.ApproveTarget {
		return fmt.Errorf("target specification %s ERC20 initial state differs from frozen v2", fx.ID)
	}
	nonce := uint64(1)
	if fx.HelperContract != "" {
		nonce++
	}
	expectedAddress := crypto.CreateAddress(deployer, nonce)
	if !strings.EqualFold(token.Address, expectedAddress.Hex()) {
		return fmt.Errorf("target specification %s ERC20 address differs from deployment order", fx.ID)
	}
	absolute, err := filepath.Abs(filepath.Join(root, token.SourcePath))
	if err != nil {
		return err
	}
	within, err := filepath.Rel(root, absolute)
	if err != nil || within == ".." || strings.HasPrefix(within, ".."+string(filepath.Separator)) {
		return fmt.Errorf("target specification ERC20 source must stay inside the repository")
	}
	source, err := os.ReadFile(absolute)
	if err != nil {
		return err
	}
	if sha256Hex(source) != token.SourceSHA256 {
		return fmt.Errorf("pinned ERC20 source hash changed: %s", token.SourcePath)
	}
	compiled, _, _, err := compileStandardJSON(token.Solc, token.EVMVersion, token.SourceKey, source, token.Contract)
	if err != nil {
		return err
	}
	if sha256Hex(compiled.Init) != token.InitSHA256 || sha256Hex(compiled.Runtime) != token.RuntimeSHA256 {
		return fmt.Errorf("ERC20 bytecode hash changed for %s", fx.ID)
	}
	for _, signature := range []string{
		"totalSupply()", "balanceOf(address)", "transfer(address,uint256)",
		"transferFrom(address,address,uint256)", "approve(address,uint256)", "allowance(address,address)",
	} {
		if _, ok := specMethodBySignature(compiled.ABI, signature); !ok {
			return fmt.Errorf("standard ERC20 lacks %s", signature)
		}
	}
	if len(compiled.ABI.Constructor.Inputs) != 1 || compiled.ABI.Constructor.Inputs[0].Type.String() != "uint256" {
		return fmt.Errorf("standard ERC20 constructor must take its total supply")
	}
	totalSupply, _ := new(big.Int).SetString(token.TotalSupply, 10)
	fx.ERC20SourcePath = absolute
	fx.ERC20Contract = token.Contract
	fx.ERC20ABI, fx.ERC20ABIJSON = compiled.ABI, compiled.ABIJSON
	fx.ERC20Init, fx.ERC20Runtime = compiled.Init, compiled.Runtime
	fx.ERC20Address, fx.ERC20TotalSupply, fx.ERC20ApproveTarget = expectedAddress, totalSupply, token.ApproveTarget
	return nil
}

// specMethodBySignature resolves a canonical "name(types)" signature against
// the geth ABI, whose Methods map is keyed by bare name.
func specMethodBySignature(contractABI abi.ABI, signature string) (*abi.Method, bool) {
	for _, method := range contractABI.Methods {
		if method.Sig == signature {
			found := method
			return &found, true
		}
	}
	return nil, false
}

func containsString(items []string, item string) bool {
	for _, candidate := range items {
		if candidate == item {
			return true
		}
	}
	return false
}

type specBuild struct {
	Compiler            string `json:"compiler"`
	SolcBinary          string `json:"solc_binary_sha256"`
	EVMVersion          string `json:"evm_version"`
	SourceKey           string `json:"source_key"`
	ArchWrapped         bool   `json:"arch_x86_64_wrapped"`
	ForceSendInitSHA256 string `json:"force_send_init_sha256,omitempty"`
}

// compileStandardJSON runs one solc-select compiler in standard-JSON mode with
// the frozen settings: optimizer off and one EVM version. An x86_64 binary
// that cannot start natively is retried through arch. It returns the compiled
// contract, the compiler binary's SHA-256 and whether arch was needed.
func compileStandardJSON(solcVersion, evmVersion, sourceKey string, source []byte, contract string) (externalCompilation, string, bool, error) {
	var compiled externalCompilation
	home, err := os.UserHomeDir()
	if err != nil {
		return compiled, "", false, err
	}
	binaryName := "solc-" + solcVersion
	solc := filepath.Join(home, ".solc-select", "artifacts", binaryName, binaryName)
	binary, err := os.ReadFile(solc)
	if err != nil {
		return compiled, "", false, fmt.Errorf("solc %s is not installed through solc-select: %w", solcVersion, err)
	}
	binarySHA := sha256Hex(binary)
	wrapped := false
	if probe := exec.Command(solc, "--version").Run(); probe != nil {
		if probe = exec.Command("arch", "-x86_64", solc, "--version").Run(); probe != nil {
			return compiled, binarySHA, wrapped, fmt.Errorf("solc %s cannot start: %w", solcVersion, probe)
		}
		wrapped = true
	}
	payload := map[string]any{
		"language": "Solidity",
		"sources":  map[string]any{sourceKey: map[string]string{"content": string(source)}},
		"settings": map[string]any{
			"optimizer":       map[string]any{"enabled": false},
			"evmVersion":      evmVersion,
			"outputSelection": map[string]any{"*": map[string][]string{"*": {"abi", "evm.bytecode.object", "evm.deployedBytecode.object"}}},
		},
	}
	input, err := json.Marshal(payload)
	if err != nil {
		return compiled, binarySHA, wrapped, err
	}
	var command *exec.Cmd
	if wrapped {
		command = exec.Command("arch", "-x86_64", solc, "--standard-json")
	} else {
		command = exec.Command(solc, "--standard-json")
	}
	command.Stdin = bytes.NewReader(input)
	output, err := command.Output()
	if err != nil {
		return compiled, binarySHA, wrapped, fmt.Errorf("solc %s standard JSON failed: %w", solcVersion, err)
	}
	var document struct {
		Errors []struct {
			Severity, Message, Type string
		} `json:"errors"`
		Contracts map[string]map[string]struct {
			ABI json.RawMessage `json:"abi"`
			EVM struct {
				Bytecode         struct{ Object string } `json:"bytecode"`
				DeployedBytecode struct{ Object string } `json:"deployedBytecode"`
			} `json:"evm"`
		} `json:"contracts"`
	}
	if err := json.Unmarshal(output, &document); err != nil {
		return compiled, binarySHA, wrapped, err
	}
	for _, item := range document.Errors {
		if item.Severity == "error" || item.Type == "JSONError" {
			return compiled, binarySHA, wrapped, fmt.Errorf("solc error: %s", item.Message)
		}
	}
	found, ok := document.Contracts[sourceKey][contract]
	if !ok {
		return compiled, binarySHA, wrapped, fmt.Errorf("standard JSON did not return %s", contract)
	}
	compiled.ABIJSON = found.ABI
	compiled.ABI, err = abi.JSON(bytes.NewReader(found.ABI))
	if err != nil {
		return compiled, binarySHA, wrapped, err
	}
	compiled.Init, err = hex.DecodeString(strings.TrimPrefix(found.EVM.Bytecode.Object, "0x"))
	if err != nil {
		return compiled, binarySHA, wrapped, err
	}
	compiled.Runtime, err = hex.DecodeString(strings.TrimPrefix(found.EVM.DeployedBytecode.Object, "0x"))
	if err != nil {
		return compiled, binarySHA, wrapped, err
	}
	if len(compiled.Init) == 0 || len(compiled.Runtime) == 0 {
		return compiled, binarySHA, wrapped, fmt.Errorf("external compilation returned empty bytecode")
	}
	return compiled, binarySHA, wrapped, nil
}

// compileSpec reproduces the frozen compilation of the target source.
func compileSpec(spec targetSpec, source []byte) (externalCompilation, specBuild, error) {
	var compiled externalCompilation
	build := specBuild{Compiler: "solc " + spec.Solc + " standard-json", EVMVersion: spec.EVMVersion, SourceKey: spec.SourceKey}
	result, binarySHA, wrapped, err := compileStandardJSON(spec.Solc, spec.EVMVersion, spec.SourceKey, source, spec.Contract)
	if err != nil {
		return compiled, build, err
	}
	build.SolcBinary, build.ArchWrapped = binarySHA, wrapped
	return result, build, nil
}

// forceSendSource is adapter infrastructure for a declared third-party
// balance. Its SHA-256 is pinned so a silent edit cannot change the funding
// path.
const forceSendSourceSHA256 = "5bf12af921292096a89c9cb24995673df712c469c23175c962da919d2ef7ae04"
const forceSendCompiler = "0.5.17"

func loadForceSend(root string) (init []byte, contractABI abi.ABI, path string, err error) {
	path = filepath.Join(root, "adapters", "medusa", "support", "ForceSend.sol")
	source, err := os.ReadFile(path)
	if err != nil {
		return nil, abi.ABI{}, path, err
	}
	if sha256Hex(source) != forceSendSourceSHA256 {
		return nil, abi.ABI{}, path, fmt.Errorf("pinned ForceSend source changed")
	}
	compiled, _, _, err := compileStandardJSON(forceSendCompiler, "byzantium", "ForceSend.sol", source, "ForceSend")
	if err != nil {
		return nil, abi.ABI{}, path, err
	}
	return compiled.Init, compiled.ABI, path, nil
}

// forceSendCalldata is the ForceSend creation call that hands the declared
// balance to the target.
func forceSendCalldata(fx *fixture) []byte {
	data := append([]byte(nil), fx.ForceSendInit...)
	return append(data, common.LeftPadBytes(targetAddress.Bytes(), 32)...)
}

// forceSendFunds commits one ForceSend deployment message that hands the
// declared third-party balance to the target. It is an ordinary message, so
// Medusa's chain clones reproduce it when they replay the base chain; a direct
// state write would not survive that replay.
func forceSendFunds(fx *fixture, testChain *chain.TestChain) error {
	block, err := testChain.PendingBlockCreate()
	if err != nil {
		return err
	}
	message := calls.NewCallMessage(deployer, nil, 0, new(big.Int).Set(fx.ConstructorWei), 0, nil, nil, nil, forceSendCalldata(fx))
	message.FillFromTestChainProperties(testChain)
	if err := testChain.PendingBlockAddTx(message.ToCoreMessage()); err != nil {
		return err
	}
	if err := testChain.PendingBlockCommit(); err != nil {
		return err
	}
	result := block.MessageResults[len(block.MessageResults)-1]
	if result.Receipt.Status != gethTypes.ReceiptStatusSuccessful {
		return fmt.Errorf("forced send of the declared target balance failed: %v", result.ExecutionResult.Err)
	}
	if balance := testChain.State().GetBalance(targetAddress).ToBig(); balance.Cmp(fx.ConstructorWei) != 0 {
		return fmt.Errorf("forced send left %s wei on the target", balance)
	}
	return nil
}

// specConstructorSuffix appends the declared constructor arguments to the init
// code. Medusa passes them by name during fuzz runs; a direct replay packs them
// in ABI order here, so both paths deploy the same storage.
func specConstructorSuffix(fx *fixture) ([]byte, error) {
	inputs := fx.ABI.Constructor.Inputs
	if len(inputs) == 0 {
		return nil, nil
	}
	values := make([]any, 0, len(inputs))
	for _, input := range inputs {
		raw, ok := fx.Spec.ConstructorArgs[input.Name]
		if !ok {
			return nil, fmt.Errorf("constructor argument %s is not declared", input.Name)
		}
		if input.Type.String() == "address" {
			text, ok := raw.(string)
			if !ok {
				return nil, fmt.Errorf("constructor argument %s must be a 20-byte hex address", input.Name)
			}
			value, err := parseStaticABIInput(input.Type, text)
			if err != nil {
				return nil, fmt.Errorf("constructor argument %s: %w", input.Name, err)
			}
			values = append(values, value)
			continue
		}
		// Medusa decodes constructor arguments from JSON and wants integers as
		// strings; a bare JSON number is accepted as well.
		value := new(big.Int)
		switch typed := raw.(type) {
		case string:
			parsed, ok := new(big.Int).SetString(typed, 10)
			if !ok || parsed.Sign() < 0 || (len(typed) > 1 && typed[0] == '0') {
				return nil, fmt.Errorf("constructor argument %s must be a decimal string", input.Name)
			}
			value = parsed
		case float64:
			if typed < 0 || typed != math.Trunc(typed) || typed > math.MaxInt64 {
				return nil, fmt.Errorf("constructor argument %s must be a small non-negative integer", input.Name)
			}
			value, _ = new(big.Float).SetFloat64(typed).Int(new(big.Int))
		default:
			return nil, fmt.Errorf("constructor argument %s must be an integer", input.Name)
		}
		goType := input.Type.GetType()
		if goType == reflect.TypeOf(new(big.Int)) {
			values = append(values, value)
			continue
		}
		native := reflect.New(goType).Elem()
		if native.Kind() < reflect.Uint || native.Kind() > reflect.Uint64 || !value.IsUint64() {
			return nil, fmt.Errorf("constructor argument %s is not an unsigned integer", input.Name)
		}
		native.SetUint(value.Uint64())
		values = append(values, native.Interface())
	}
	return inputs.Pack(values...)
}

// specInputValues is the generic direct-replay model. Address inputs come from
// the replay request when it names them; an unnamed first address is the other
// sender, so a transfer is never silently redirected to the caller itself.
// Every uint256 input carries the replayed argument.
func specInputValues(method abi.Method, argument *big.Int, named []string, inputs []typedABIInput) ([]any, error) {
	if len(inputs) > 0 {
		if argument != nil || len(named) > 0 {
			return nil, fmt.Errorf("replay of %s mixes typed and legacy inputs", method.Sig)
		}
		return parseTypedABIInputs(method, inputs)
	}
	values := []any{}
	addresses := 0
	for _, input := range method.Inputs {
		switch input.Type.String() {
		case "address":
			text := other.Hex()
			if addresses == 1 {
				text = actor.Hex()
			}
			if addresses < len(named) {
				text = named[addresses]
			}
			if len(text) != 42 || !strings.HasPrefix(strings.ToLower(text), "0x") {
				return nil, fmt.Errorf("replay of %s needs a 20-byte hex address, got %q", method.Sig, text)
			}
			decoded, err := hex.DecodeString(text[2:])
			if err != nil || len(decoded) != 20 {
				return nil, fmt.Errorf("replay of %s has an invalid address %q", method.Sig, text)
			}
			values = append(values, common.BytesToAddress(decoded))
			addresses++
		case "uint256":
			if argument == nil {
				return nil, fmt.Errorf("replay of %s needs its uint256 argument", method.Sig)
			}
			values = append(values, argument)
		default:
			return nil, fmt.Errorf("generic replay supports only address and uint256 inputs, not %s", input.Type.String())
		}
	}
	if argument != nil && len(values) == addresses {
		return nil, fmt.Errorf("replay of %s does not take a uint256 argument", method.Sig)
	}
	return values, nil
}
