package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/crytic/medusa-geth/accounts/abi"
	"github.com/crytic/medusa-geth/common"
	gethTypes "github.com/crytic/medusa-geth/core/types"
	"github.com/crytic/medusa-geth/crypto"
	"github.com/crytic/medusa-geth/eth/tracers"
	"github.com/crytic/medusa/chain"
	chainconfig "github.com/crytic/medusa/chain/config"
	chainTypes "github.com/crytic/medusa/chain/types"
	"github.com/crytic/medusa/fuzzing/calls"
	"github.com/holiman/uint256"
)

// externalTarget describes one unchanged upstream contract.
// The observer reads a public getter from a separate, discarded call. It does
// not require observe(), invariantHolds(), or propertyHolds() on the target.
type externalTarget struct {
	ID               string
	Contract         string
	SourceFile       string
	SourceDir        string
	Solc             string
	EVMVersion       string
	Allowed          []string
	Getter           string
	PropertyID       string
	SourceSHA256     string
	InitSHA256       string
	RuntimeSHA256    string
	RevertedExpected string
	ConstructorArgs  map[string]any
	ConstructorWei   string
}

var externalTargets = map[string]externalTarget{
	"sb_auction_refund_dos": {
		ID: "sb_auction_refund_dos", Contract: "DosAuction", SourceFile: "auction.sol",
		SourceDir: "evidence/external-40/pinned/smartbugs-230e64912347/dataset/denial_of_service",
		Solc:      "0.4.26", EVMVersion: "byzantium",
		Allowed: []string{"bid()"}, PropertyID: "eligible_higher_bid_must_succeed",
		SourceSHA256:  "85952d4855d88d2870b14816dddd238c13f5b70bea0950564c1563e1a80f2438",
		InitSHA256:    "82de812c68675c123e89c121dff6771869d5fbe11c4d2682e9129aef7139a1df",
		RuntimeSHA256: "a36070a598f848f072a32d04412e0c3a248de6c26cd0552f7048949decd7fb89",
	},
	"sb_simple_dao_reentry": {
		ID: "sb_simple_dao_reentry", Contract: "SimpleDAO", SourceFile: "simple_dao.sol",
		SourceDir: "evidence/external-40/pinned/smartbugs-230e64912347/dataset/reentrancy",
		Solc:      "0.4.26", EVMVersion: "byzantium",
		Allowed: []string{"donate(address)", "withdraw(uint256)"}, PropertyID: "attacker_payout_not_above_donation",
		SourceSHA256:  "40ffea56c722280688eba923676992d20be7623dcf724393c1c7ca1ef24e0ae5",
		InitSHA256:    "a614d48e7f0f162acd4da89f34fcfa33f5d79886967320cafcdfa3cce9cd4163",
		RuntimeSHA256: "3294d8f7f93e18cb1e57f258c7001ddde23361fcc7d14f9234b0b967b60dd04f",
	},
	"sb_timelock_funded_overflow": {
		ID: "sb_timelock_funded_overflow", Contract: "TimeLock", SourceFile: "timelock.sol",
		SourceDir: "evidence/external-40/pinned/smartbugs-230e64912347/dataset/arithmetic",
		Solc:      "0.4.26", EVMVersion: "byzantium",
		Allowed: []string{"deposit()", "increaseLockTime(uint256)", "withdraw()"}, PropertyID: "funded_lock_extension_never_shortens_deadline",
		SourceSHA256:  "1f079a3b8bb6ce973d62d93e1872f96bc3be4db53a9102230fa8c59b70ab0bb4",
		InitSHA256:    "e20ade52583a25a568fd8d8db3d68349fdf97cf2d9659cf07ed0092347d54120",
		RuntimeSHA256: "46ec6edc06fda540df182ea478b28220becd20a7adde50c044ed911b439a7fa5",
	},
	"sb_tokensale_price_overflow": {
		ID: "sb_tokensale_price_overflow", Contract: "TokenSaleChallenge", SourceFile: "tokensalechallenge.sol",
		SourceDir: "evidence/external-40/pinned/smartbugs-230e64912347/dataset/arithmetic",
		Solc:      "0.4.26", EVMVersion: "byzantium",
		Allowed: []string{"buy(uint256)", "sell(uint256)"}, PropertyID: "token_credit_and_payout_backed_by_payment",
		ConstructorArgs: map[string]any{"_player": "0x0000000000000000000000000000000000010000"},
		ConstructorWei:  "1000000000000000000",
		SourceSHA256:    "2d5ef1bfd7cb877614fa2c00656fc7a9a536e25081bdec494b09ae6be6e6bd58",
		InitSHA256:      "73817058382b47e0cf2a0ca64b6bc64d133aa7341692b4c9ea80a59ebe86972f",
		RuntimeSHA256:   "35ba5da420af12e8c4ce332e8c42f91d8e8e16748bb18bfd3a29de31d90b1fdb",
	},
	"sb_multiowned_missing_guard": {
		ID: "sb_multiowned_missing_guard", Contract: "TestContract", SourceFile: "multiowned_vulnerable.sol",
		SourceDir: "evidence/external-40/pinned/smartbugs-230e64912347/dataset/access_control",
		Solc:      "0.4.26", EVMVersion: "byzantium",
		Allowed: []string{"newOwner(address)", "deleteOwner(address)", "withdrawAll()"}, PropertyID: "outsider_cannot_add_owner",
		SourceSHA256:  "ee0df823e630dd8fc538222bfb82ad97fd563b9f1185e3eba3d02dfefd812fc6",
		InitSHA256:    "5b102c76ecba74b8afd57ec3c4dec58af01232ef7f88823a286aae6e3e132465",
		RuntimeSHA256: "bca244a1c3bb648ba0e7a2363800bbcd8b5a0430ef4059bf429268964ef9aa23",
	},
	"sb_timelock_overflow": {
		ID: "sb_timelock_overflow", Contract: "TimeLock", SourceFile: "timelock.sol",
		SourceDir: "evidence/external-40/pinned/smartbugs-230e64912347/dataset/arithmetic",
		Solc:      "0.4.26", EVMVersion: "byzantium",
		Allowed: []string{"deposit()", "increaseLockTime(uint256)", "withdraw()"}, PropertyID: "lock_extension_never_shortens_deadline",
		SourceSHA256:  "1f079a3b8bb6ce973d62d93e1872f96bc3be4db53a9102230fa8c59b70ab0bb4",
		InitSHA256:    "e20ade52583a25a568fd8d8db3d68349fdf97cf2d9659cf07ed0092347d54120",
		RuntimeSHA256: "46ec6edc06fda540df182ea478b28220becd20a7adde50c044ed911b439a7fa5",
	},
	"sb_wallet02_refund_nosub": {
		ID: "sb_wallet02_refund_nosub", Contract: "Wallet", SourceFile: "wallet_02_refund_nosub.sol",
		SourceDir: "evidence/external-40/pinned/smartbugs-230e64912347/dataset/access_control",
		Solc:      "0.4.26", EVMVersion: "byzantium",
		Allowed: []string{"deposit()", "refund()", "withdraw(uint256)"}, PropertyID: "cumulative_payout_not_above_deposit",
		SourceSHA256:  "3bf849eea5a234dcf2755aa526f934b3edfa560ee7eac3d70385887e3bc6ff79",
		InitSHA256:    "b9fb371ff3a4ea692e4622b0bb4199995a77c7bc3918bd3a91970084b439093f",
		RuntimeSHA256: "26a9db022b81f68c8db20ca624bf560c995d8b2b3b9b4c2f0b85ff049b8a8748",
	},
	"sb_name_registrar_alias": {
		ID: "sb_name_registrar_alias", Contract: "NameRegistrar", SourceFile: "name_registrar.sol",
		SourceDir: "evidence/external-40/pinned/smartbugs-230e64912347/dataset/other",
		Solc:      "0.4.26", EVMVersion: "byzantium", Getter: "unlocked",
		Allowed: []string{"register(bytes32,address)"}, PropertyID: "locked_registrar_stays_locked",
		SourceSHA256:  "03a03f323371396aba97a192af5aea40bba82449ffb0425905dc5031152f1b88",
		InitSHA256:    "f4120ab25a1c07960799603dd83fc8e7080d4c87135e181f7f25d00d84dc56d0",
		RuntimeSHA256: "fef5b866d8a000d29438268323fea3867b392d4f4256c1addda186cd6433c261",
	},
	"sb_wallet04_confused_sign": {
		ID: "sb_wallet04_confused_sign", Contract: "Wallet", SourceFile: "wallet_04_confused_sign.sol",
		SourceDir: "evidence/external-40/pinned/smartbugs-230e64912347/dataset/access_control",
		Solc:      "0.4.26", EVMVersion: "byzantium",
		Allowed: []string{"deposit()", "withdraw(uint256)"}, PropertyID: "withdraw_with_no_credit",
		SourceSHA256:  "5ec3d85c76b1f1a15ec1295085087f1d969742bdc2aaf9c6fb1a79bfffa8735d",
		InitSHA256:    "c5808abcf74b2717e3739ae6db374c7409acf327465364287c2465d9b0559040",
		RuntimeSHA256: "bfa5d6482726a7c252b62e8afb8deb4870ff54732c20197dc71ed4220a79cd3b",
	},
	"sb_missing_constructor": {
		ID: "sb_missing_constructor", Contract: "Missing", SourceFile: "incorrect_constructor_name1.sol",
		SourceDir: "evidence/external-40/pinned/smartbugs-230e64912347/dataset/access_control",
		Solc:      "0.4.26", EVMVersion: "byzantium",
		Allowed: []string{"IamMissing()", "withdraw()"}, PropertyID: "outsider_cannot_claim_owner",
		SourceSHA256:  "d918731cebddf34ad385dd799691237e0ec1aab09f34ce7eb6bbe83ec86cd8c8",
		InitSHA256:    "2c7a1672b99eca8542aef4ad0f4a2ccdeb6a4f604fbaa05caef67ddeb63976e7",
		RuntimeSHA256: "4a6a74e5149950c2d52ef501c0b8d4f44b21e3d134f47cd595e20e6a8a75c7d4",
	},
	"sb_map_owner_alias": {
		ID: "sb_map_owner_alias", Contract: "Map", SourceFile: "mapping_write.sol",
		SourceDir: "evidence/external-40/pinned/smartbugs-230e64912347/dataset/access_control",
		Solc:      "0.4.26", EVMVersion: "byzantium", Getter: "owner",
		Allowed: []string{"set(uint256,uint256)"}, PropertyID: "map_owner_unchanged",
		SourceSHA256:  "a4c6ab0924feb97c929511f65e9f86a82ca5efa307aa29dcae69a21d2fc0fbd6",
		InitSHA256:    "d9f3291736932a9390134003492666534dda7258755692ce72aa7c5b30b5494b",
		RuntimeSHA256: "11c8edcf77a7a715d575f97c393716e041afce4a666915867972121f5e2885e5",
	},
	"bec_batchoverflow": {
		ID: "bec_batchoverflow", Contract: "BecToken", SourceFile: "BECToken.sol",
		SourceDir: "evidence/stage6/pinned/sb-heists-ac0fbc2/dataset/arithmetic/sources",
		Solc:      "0.4.26", EVMVersion: "byzantium", Getter: "balanceOf",
		Allowed:       []string{"approve(address,uint256)", "batchTransfer(address[],uint256)", "transfer(address,uint256)"},
		PropertyID:    "bec_unbacked_spend",
		SourceSHA256:  "5765dccd66c76ce39da689c314364dc380e0b6a984ad351c5f81eb8e35e749b9",
		InitSHA256:    "d7d89ce94d597259252894cb4b1865efa99cbfdbd6cb2aad76d93b48fa371279",
		RuntimeSHA256: "796e2224ec165409f4df854f2a107d1a0772428492bfbc219c086c1ababbb058",
	},
	"sb_single_tx_monotonic": {
		ID: "sb_single_tx_monotonic", Contract: "IntegerOverflowSingleTransaction", SourceFile: "overflow_single_tx.sol",
		Solc: "0.4.26", EVMVersion: "byzantium", Getter: "count",
		Allowed: []string{"overflowaddtostate(uint256)", "underflowtostate(uint256)"}, PropertyID: "state_arithmetic_monotonic",
		SourceSHA256:  "ebeff1cc498b96abded07057158ec078e8eb1abe610eefdcbc7d6dbcaa497d63",
		InitSHA256:    "a53d511c1fb004d33cfbd22255c39c581ddd64267b6871ec56c6db97ed0815e3",
		RuntimeSHA256: "e652b64a1495c68b0438250efac6ceefde54c27327ba1e1da3c63aa785368114",
	},
	"sb_fibonacci_postcondition": {
		ID: "sb_fibonacci_postcondition", Contract: "FibonacciLib", SourceFile: "FibonacciBalance.sol",
		SourceDir: "evidence/external-controlled-study/upstream", Solc: "0.4.26", EVMVersion: "byzantium",
		Allowed: []string{"setStart(uint256)", "setFibonacci(uint256)"}, Getter: "calculatedFibNumber",
		PropertyID:    "fibonacci_result_at_least_start",
		SourceSHA256:  "784009c0758940079bd3a7402a3acdf60e3a9a659012e19b0aa21dbc9c0a35ab",
		InitSHA256:    "7fcec9f2410539708557811678b5199baae9e637813b07bd41d1221079cbb7d6",
		RuntimeSHA256: "4af91b1568aa5762187b496b70dfe09ab033fa154005dbc3a38dfcbc93cd43a9",
	},
	"sbe_array": {
		ID: "sbe_array", Contract: "Array", SourceFile: "Array.sol",
		SourceDir: "evidence/external-array/upstream", Solc: "0.8.36", EVMVersion: "shanghai",
		Allowed: []string{"push(uint256)", "remove(uint256)"}, Getter: "getArr",
		SourceSHA256:  "308928119e25ce903480bd8a6493883bed98ff89567321f2ed703db259ead779",
		InitSHA256:    "0cc1a5fd2c881971c7cc8ece97d3b45af35732a14da74a888fe7ffd20e4adf6a",
		RuntimeSHA256: "0e3e05efbb31a6e783a4e0dcd6d885802a2a8d4b333dc61fe34fde4265a93314",
	},
	"sb_multitx_onefunc": {
		ID: "sb_multitx_onefunc", Contract: "IntegerOverflowMultiTxOneFuncFeasible",
		SourceFile: "integer_overflow_multitx_onefunc_feasible.sol",
		Solc:       "0.4.26", EVMVersion: "byzantium", Getter: "count",
		Allowed: []string{"run(uint256)"}, PropertyID: "count_after_subtraction_at_most_initial",
		SourceSHA256:  "2467c66a24f705b43c93495ffe8c065659507d2f2ff00d6affb9a72344606869",
		InitSHA256:    "c700452a7ce1c5a76c249d38292467936ca28b46181fc4b6d2d8c43e17db020f",
		RuntimeSHA256: "4870f963b1ba31a6bffd2a2be1be88a6bacbf847cbe4c65162ac7b3c69110468",
	},
	"sb_multitx_multifunc": {
		ID: "sb_multitx_multifunc", Contract: "IntegerOverflowMultiTxMultiFuncFeasible",
		SourceFile: "integer_overflow_multitx_multifunc_feasible.sol",
		Solc:       "0.4.26", EVMVersion: "byzantium", Getter: "count",
		Allowed: []string{"init()", "run(uint256)"}, PropertyID: "count_after_subtraction_at_most_initial",
		SourceSHA256:  "b4751ff85a668932e084d03b08992f62b85f3a62dea2224d7f93eafe5628188f",
		InitSHA256:    "8721c06b65873de26c482232130694c2933c00bb7e2d62cb40f10e8c7f9bbc96",
		RuntimeSHA256: "41c39ee51736cf43185b9763bacdcba81d7eed56feb1a6d3ef83cf81fee9bd19",
	},
	"sb_overflow_benign": {
		ID: "sb_overflow_benign", Contract: "IntegerOverflowBenign1",
		SourceFile: "integer_overflow_benign_1.sol",
		Solc:       "0.4.26", EVMVersion: "byzantium", Getter: "count",
		Allowed: []string{"run(uint256)"}, PropertyID: "local_arithmetic_preserves_count",
		SourceSHA256:  "7f05171b2d6c4611145729a0444d31d7e07d70743995520df4641f17929495c3",
		InitSHA256:    "06e733c70b25895cff6870ce6fdf75a7f964c680b4c88ee7d4661a9739c5023a",
		RuntimeSHA256: "ddcb385940ab9031b9ffe4f21ac5af4331e33f6da48d2d2b514fb806b0c1cf92",
	},
}

func externalScenario(id string) bool {
	_, ok := externalTargets[id]
	return ok
}

func loadExternalFixture(id string) (*fixture, error) {
	spec, ok := externalTargets[id]
	if !ok {
		return nil, fmt.Errorf("unsupported external scenario %q", id)
	}
	root, err := repositoryRoot()
	if err != nil {
		return nil, err
	}
	sourceDir := spec.SourceDir
	if sourceDir == "" {
		sourceDir = "evidence/stage6/pinned/sb-heists-ac0fbc2/dataset/arithmetic/sources"
	}
	sourcePath := filepath.Join(root, sourceDir, spec.SourceFile)
	source, err := os.ReadFile(sourcePath)
	if err != nil {
		return nil, err
	}
	if sha256Hex(source) != spec.SourceSHA256 {
		return nil, fmt.Errorf("pinned external source hash changed: %s", spec.SourceFile)
	}
	compiled, err := compileExternal(spec, source)
	if err != nil {
		return nil, err
	}
	if sha256Hex(compiled.Init) != spec.InitSHA256 || sha256Hex(compiled.Runtime) != spec.RuntimeSHA256 {
		return nil, fmt.Errorf("external bytecode hash changed for %s", id)
	}
	allowed := map[string]bool{}
	for _, signature := range spec.Allowed {
		allowed[signature] = true
	}
	if spec.Getter != "" {
		if _, ok := compiled.ABI.Methods[spec.Getter]; !ok {
			return nil, fmt.Errorf("external contract %s has no public %s getter", spec.Contract, spec.Getter)
		}
	}
	if spec.PropertyID == "fibonacci_result_at_least_start" {
		if _, ok := compiled.ABI.Methods["start"]; !ok {
			return nil, fmt.Errorf("external Fibonacci source has no start getter")
		}
	}
	constructorWei := new(big.Int)
	if spec.ConstructorWei != "" {
		if _, ok := constructorWei.SetString(spec.ConstructorWei, 10); !ok || constructorWei.Sign() < 0 {
			return nil, fmt.Errorf("invalid pinned constructor wei for %s", id)
		}
	}
	fx := &fixture{
		ID: id, Contract: spec.Contract, Suffix: "run", Safety: spec.PropertyID != "", PropertyID: spec.PropertyID,
		External: true, Getter: spec.Getter, RevertedExpected: "none",
		Root: root, Project: filepath.Dir(sourcePath), SourcePath: sourcePath,
		ABI: compiled.ABI, ArtifactABI: compiled.ABIJSON,
		Init: compiled.Init, Runtime: compiled.Runtime, Allowed: allowed,
		ConstructorArgs: spec.ConstructorArgs, ConstructorWei: constructorWei,
	}
	if id == "sb_simple_dao_reentry" || id == "sb_auction_refund_dos" {
		helper := externalTarget{Contract: "SimpleDAOBoundedCaller", SourceFile: "SimpleDAOBoundedCaller.sol",
			SourceDir: "evidence/external-40/pilot/simple_dao/support", Solc: "0.4.26", EVMVersion: "byzantium",
			SourceSHA256:  "df4ffdfab46816c7c095d25befddcbdb77892970ddaa173b5cdd08108325ed1b",
			InitSHA256:    "aba3da01568b5b580b2a54de2d280f3d268541750287c7483da627d3de3c358e",
			RuntimeSHA256: "5200d3254675f2575378325a9d38ab4e825eb4c0ae729666a43ab07ebf4ab33d"}
		if id == "sb_auction_refund_dos" {
			helper = externalTarget{Contract: "AuctionRejectingBidder", SourceFile: "AuctionRejectingBidder.sol",
				SourceDir: "evidence/external-40/source_review_v3/auction/support", Solc: "0.4.26", EVMVersion: "byzantium",
				SourceSHA256:  "03e54b75ca7c58f75aec3a6e95d5edc6f29bce6e0990982f88b374eba56e0321",
				InitSHA256:    "f9c77cebe58808678ef9ed0f2ac3814fc9828800f676317e70530e54387b907e",
				RuntimeSHA256: "95b18a99a46cf85cbc8a83b149cf132db13310074a2384245c4ffd88b0229bf7"}
		}
		fx.HelperSourcePath = filepath.Join(root, helper.SourceDir, helper.SourceFile)
		helperSource, readErr := os.ReadFile(fx.HelperSourcePath)
		if readErr != nil || sha256Hex(helperSource) != helper.SourceSHA256 {
			return nil, fmt.Errorf("pinned SimpleDAO helper source changed: %v", readErr)
		}
		helperCompiled, compileErr := compileExternal(helper, helperSource)
		if compileErr != nil || sha256Hex(helperCompiled.Init) != helper.InitSHA256 || sha256Hex(helperCompiled.Runtime) != helper.RuntimeSHA256 {
			return nil, fmt.Errorf("pinned SimpleDAO helper compilation changed: %v", compileErr)
		}
		fx.HelperContract = helper.Contract
		fx.HelperABI, fx.HelperABIJSON = helperCompiled.ABI, helperCompiled.ABIJSON
		fx.HelperInit, fx.HelperRuntime = helperCompiled.Init, helperCompiled.Runtime
		if id == "sb_simple_dao_reentry" {
			fx.CallbackRuntime = helperCompiled.Runtime
		}
	}
	return fx, nil
}

type externalCompilation struct {
	ABI     abi.ABI
	ABIJSON json.RawMessage
	Init    []byte
	Runtime []byte
}

func compileExternal(spec externalTarget, source []byte) (externalCompilation, error) {
	var compiled externalCompilation
	legacy := spec.Solc == "0.4.26" && spec.EVMVersion == "byzantium"
	if !legacy && (spec.Solc != "0.8.36" || spec.EVMVersion != "shanghai") {
		return compiled, fmt.Errorf("unsupported external compiler request")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return compiled, err
	}
	compiler := "solc-" + spec.Solc
	solc := filepath.Join(home, ".solc-select", "artifacts", compiler, compiler)
	payload := map[string]any{
		"language": "Solidity",
		"sources":  map[string]any{spec.SourceFile: map[string]string{"content": string(source)}},
		"settings": map[string]any{
			"optimizer":  map[string]any{"enabled": false},
			"evmVersion": spec.EVMVersion,
			"outputSelection": map[string]any{
				"*": map[string][]string{"*": {"abi", "evm.bytecode.object", "evm.deployedBytecode.object"}},
			},
		},
	}
	input, err := json.Marshal(payload)
	if err != nil {
		return compiled, err
	}
	command := exec.Command(solc, "--standard-json")
	if legacy {
		command = exec.Command("arch", "-x86_64", solc, "--standard-json")
	}
	command.Stdin = bytes.NewReader(input)
	output, err := command.Output()
	if err != nil {
		return compiled, fmt.Errorf("solc %s standard JSON failed: %w", spec.Solc, err)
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
		return compiled, err
	}
	for _, item := range document.Errors {
		if item.Severity == "error" || item.Type == "JSONError" {
			return compiled, fmt.Errorf("solc error: %s", item.Message)
		}
	}
	fileContracts := document.Contracts[spec.SourceFile]
	contract, ok := fileContracts[spec.Contract]
	if !ok {
		return compiled, fmt.Errorf("standard JSON did not return %s", spec.Contract)
	}
	compiled.ABIJSON = contract.ABI
	compiled.ABI, err = abi.JSON(bytes.NewReader(contract.ABI))
	if err != nil {
		return compiled, err
	}
	compiled.Init, err = hex.DecodeString(strings.TrimPrefix(contract.EVM.Bytecode.Object, "0x"))
	if err != nil {
		return compiled, err
	}
	compiled.Runtime, err = hex.DecodeString(strings.TrimPrefix(contract.EVM.DeployedBytecode.Object, "0x"))
	if err != nil {
		return compiled, err
	}
	if len(compiled.Init) == 0 || len(compiled.Runtime) == 0 {
		return compiled, fmt.Errorf("external compilation returned empty bytecode")
	}
	return compiled, nil
}

func externalCompilerLabel(fx *fixture) string {
	if fx.Spec != nil {
		return fx.Build.Compiler
	}
	return externalTargets[fx.ID].compilerLabel()
}

func externalEVMVersion(fx *fixture) string {
	if fx.Spec != nil {
		return fx.Spec.EVMVersion
	}
	return externalTargets[fx.ID].EVMVersion
}

func observeExternal(fx *fixture, testChain *chain.TestChain, step *stepRecord, previous []any, ledger map[string]string) error {
	if !fx.External {
		return fmt.Errorf("external observer used for an owned fixture")
	}
	if fx.Spec != nil {
		return observeSpec(fx, testChain, step, ledger)
	}
	if fx.ID == "bec_batchoverflow" {
		return observeBec(fx, testChain, step, previous)
	}
	if fx.ID == "sb_simple_dao_reentry" {
		return observeSimpleDAO(fx, testChain, step, previous)
	}
	if fx.ID == "sb_auction_refund_dos" {
		return observeAuction(fx, testChain, step, previous)
	}
	if fx.ID == "sb_missing_constructor" {
		return observeMissingConstructor(testChain, step)
	}
	if fx.ID == "sb_wallet04_confused_sign" {
		return observeWallet04(testChain, step, previous)
	}
	if fx.ID == "sb_wallet02_refund_nosub" {
		return observeWallet02(testChain, step, previous)
	}
	if fx.ID == "sb_timelock_overflow" {
		return observeTimeLock(testChain, step, previous, false)
	}
	if fx.ID == "sb_timelock_funded_overflow" {
		return observeTimeLock(testChain, step, previous, true)
	}
	if fx.ID == "sb_multiowned_missing_guard" {
		return observeMultiOwned(testChain, step, previous)
	}
	if fx.ID == "sb_tokensale_price_overflow" {
		return observeTokenSale(fx, testChain, step, previous)
	}
	if fx.ID == "sb_name_registrar_alias" {
		return observeNameRegistrar(fx, testChain, step)
	}
	before := testChain.State().IntermediateRoot(false)
	values, raw, err := readView(testChain, fx, fx.Getter)
	if err != nil {
		return err
	}
	if len(values) != 1 {
		return fmt.Errorf("external getter %s must return one value", fx.Getter)
	}
	if fx.PropertyID == "fibonacci_result_at_least_start" {
		startValues, startRaw, startErr := readView(testChain, fx, "start")
		if startErr != nil || len(startValues) != 1 {
			return fmt.Errorf("external Fibonacci start getter failed: %v", startErr)
		}
		start, ok := startValues[0].(*big.Int)
		if !ok || start.Sign() < 0 || start.BitLen() > 256 {
			return fmt.Errorf("external Fibonacci start is not uint256")
		}
		result, ok := values[0].(*big.Int)
		if !ok || result.Sign() < 0 || result.BitLen() > 256 {
			return fmt.Errorf("external Fibonacci result is not uint256")
		}
		step.StateDigest = sha256Hex(append(append([]byte{}, startRaw...), raw...))
		step.Observe = []any{start.String(), result.String(), "0", false}
		holds, propertyErr := externalFibonacciProperty(previous, start, result, step)
		if propertyErr != nil {
			return propertyErr
		}
		step.PropertyHolds, step.Goal = &holds, new(bool)
		*step.Goal = !holds
		step.Observe[3] = !holds
		unchanged := true
		step.InvariantHolds = &unchanged
	}
	if fx.PropertyID == "map_owner_unchanged" {
		owner, ok := values[0].(common.Address)
		if !ok {
			return fmt.Errorf("external Map owner getter did not return address")
		}
		step.StateDigest = sha256Hex(raw)
		step.Observe = []any{owner.Hex(), "0", "0", owner != (common.Address{})}
		holds := owner == (common.Address{})
		goal := !holds
		step.PropertyHolds, step.Goal = &holds, &goal
		unchanged := true
		step.InvariantHolds = &unchanged
	}
	after := testChain.State().IntermediateRoot(false)
	if before != after {
		return fmt.Errorf("external observer changed persistent state")
	}
	if fx.PropertyID != "fibonacci_result_at_least_start" && fx.PropertyID != "map_owner_unchanged" {
		step.StateDigest = sha256Hex(raw)
	}
	if step.StateRootBeforeObserver == "" {
		step.StateRootBeforeObserver = before.Hex()
	} else if step.StateRootBeforeObserver != before.Hex() {
		return fmt.Errorf("external observer root differs from the post-call root")
	}
	step.StateRootAfterObserver = after.Hex()
	step.ObserverStateUnchanged = true
	if fx.PropertyID == "fibonacci_result_at_least_start" || fx.PropertyID == "map_owner_unchanged" {
		return nil
	}
	if fx.ID == "sbe_array" {
		items, ok := values[0].([]*big.Int)
		if !ok || len(items) > 3 {
			return fmt.Errorf("external array getter did not return a bounded uint256[]")
		}
		state := make([]string, len(items))
		for i, item := range items {
			state[i] = item.String()
		}
		step.ExternalArray = &state
		return nil
	}
	value, ok := values[0].(*big.Int)
	if !ok || value.Sign() < 0 || value.BitLen() > 256 {
		return fmt.Errorf("external getter %s did not return uint256", fx.Getter)
	}
	canonical := value.String()
	step.Observe = []any{canonical, "0", "0", false}
	var holds bool
	if fx.PropertyID == "state_arithmetic_monotonic" {
		previousCount := ""
		if len(previous) > 0 {
			previousCount = fmt.Sprint(previous[0])
		}
		if previousCount == "" {
			if step.Index != 0 {
				return fmt.Errorf("external monotonic prior state is missing")
			}
			previousCount = "1"
		}
		step.ExternalCountBefore = previousCount
		holds, err = externalMonotonicProperty(previousCount, canonical, step)
	} else {
		holds, err = externalProperty(fx.PropertyID, canonical, step.Success, step.Signature)
	}
	if err != nil {
		return err
	}
	step.PropertyHolds = &holds
	goal := !holds
	step.Goal = &goal
	step.Observe[3] = goal
	unchanged := true
	step.InvariantHolds = &unchanged
	return nil
}

// The BEC oracle follows token balances on the unchanged historical source.
// The restricted property asks whether a transfer spends tokens created by an
// unchecked batch multiplication without any corresponding supply increase.
func readExternalAt(testChain *chain.TestChain, contractABI abi.ABI, to common.Address, name string, args ...any) ([]any, error) {
	data, err := contractABI.Pack(name, args...)
	if err != nil {
		return nil, err
	}
	msg := calls.NewCallMessage(actor, &to, 0, big.NewInt(0), 1000000, big.NewInt(0), big.NewInt(0), big.NewInt(0), data)
	msg.SkipNonceChecks = true
	result, err := testChain.CallContract(msg.ToCoreMessage(), nil)
	if err != nil || result == nil || result.Failed() {
		return nil, fmt.Errorf("read-only external getter %s failed: %v", name, err)
	}
	return contractABI.Unpack(name, result.ReturnData)
}

func observeSimpleDAO(fx *fixture, testChain *chain.TestChain, step *stepRecord, previous []any) error {
	before := testChain.State().IntermediateRoot(false)
	helper := crypto.CreateAddress(deployer, 1)
	readNumber := func(contractABI abi.ABI, address common.Address, name string, args ...any) (*big.Int, error) {
		values, err := readExternalAt(testChain, contractABI, address, name, args...)
		if err != nil || len(values) != 1 {
			return nil, fmt.Errorf("SimpleDAO %s getter failed: %v", name, err)
		}
		value, ok := values[0].(*big.Int)
		if !ok || value.Sign() < 0 || value.BitLen() > 256 {
			return nil, fmt.Errorf("SimpleDAO %s getter returned non-uint256", name)
		}
		return value, nil
	}
	credit, err := readNumber(fx.ABI, targetAddress, "credit", helper)
	if err != nil {
		return err
	}
	helperDonated, err := readNumber(fx.HelperABI, helper, "donated")
	if err != nil {
		return err
	}
	callbacks, err := readNumber(fx.HelperABI, helper, "callbacks")
	if err != nil {
		return err
	}
	credited := big.NewInt(0)
	previousHelperDonated := big.NewInt(0)
	directFunding := big.NewInt(0)
	if len(previous) != 0 {
		if len(previous) != 8 {
			return fmt.Errorf("SimpleDAO previous observation has wrong width")
		}
		var ok bool
		credited, ok = new(big.Int).SetString(fmt.Sprint(previous[0]), 10)
		if !ok {
			return fmt.Errorf("SimpleDAO previous credited total is invalid")
		}
		previousHelperDonated, ok = new(big.Int).SetString(fmt.Sprint(previous[1]), 10)
		if !ok {
			return fmt.Errorf("SimpleDAO previous helper donation is invalid")
		}
		directFunding, ok = new(big.Int).SetString(fmt.Sprint(previous[2]), 10)
		if !ok {
			return fmt.Errorf("SimpleDAO previous direct funding is invalid")
		}
	}
	value, ok := new(big.Int).SetString(step.Value, 10)
	if !ok || value.Sign() < 0 {
		return fmt.Errorf("SimpleDAO step value is invalid")
	}
	if step.Success && step.To == helper.Hex() && step.Signature == "deposit()" {
		credited.Add(credited, value)
		previousHelperDonated.Add(previousHelperDonated, value)
	} else if step.Success && step.To == helper.Hex() {
		directFunding.Add(directFunding, value)
	}
	if step.Success && step.To == targetAddress.Hex() && step.Signature == "donate(address)" && len(step.Arguments) == 1 && strings.EqualFold(step.Arguments[0], helper.Hex()) {
		credited.Add(credited, value)
	}
	if helperDonated.Cmp(previousHelperDonated) != 0 || credited.BitLen() > 256 || directFunding.BitLen() > 256 {
		return fmt.Errorf("SimpleDAO donation accounting differs from executed calls")
	}
	helperBalance := testChain.State().GetBalance(helper).ToBig()
	daoBalance := testChain.State().GetBalance(targetAddress).ToBig()
	if helperBalance.Cmp(directFunding) < 0 {
		return fmt.Errorf("SimpleDAO helper balance is below its direct funding")
	}
	daoPayout := new(big.Int).Sub(helperBalance, directFunding)
	goal := daoPayout.Cmp(credited) > 0
	holds, invariant := !goal, true
	values := []*big.Int{credited, helperDonated, directFunding, helperBalance, daoBalance, credit, callbacks}
	var encoded bytes.Buffer
	for _, item := range values {
		encoded.Write(item.FillBytes(make([]byte, 32)))
	}
	step.Observe = []any{credited.String(), helperDonated.String(), directFunding.String(), helperBalance.String(), daoBalance.String(), credit.String(), callbacks.String(), goal}
	step.StateDigest = sha256Hex(encoded.Bytes())
	step.Goal, step.PropertyHolds, step.InvariantHolds = &goal, &holds, &invariant
	step.ReentryCallbackCount = callbacks.String()
	after := testChain.State().IntermediateRoot(false)
	if before != after || step.StateRootBeforeObserver != before.Hex() {
		return fmt.Errorf("SimpleDAO observer changed persistent state")
	}
	step.StateRootAfterObserver = after.Hex()
	step.ObserverStateUnchanged = true
	return nil
}

// Auction liveness is checked from the original contract's two storage words.
// A failed higher bid is relevant only after the separately deployed bidder
// became frontrunner and still has its rejecting runtime.
func observeAuction(fx *fixture, testChain *chain.TestChain, step *stepRecord, previous []any) error {
	before := testChain.State().IntermediateRoot(false)
	helper := crypto.CreateAddress(deployer, 1)
	frontrunner := common.BytesToAddress(testChain.State().GetState(targetAddress, common.Hash{}).Bytes())
	currentBid := new(big.Int).SetBytes(testChain.State().GetState(targetAddress, common.BigToHash(big.NewInt(1))).Bytes())
	auctionBalance := testChain.State().GetBalance(targetAddress).ToBig()
	actorBalance := testChain.State().GetBalance(common.HexToAddress(step.From)).ToBig()
	value, ok := new(big.Int).SetString(step.Value, 10)
	if !ok || value.Sign() < 0 {
		return fmt.Errorf("Auction value is invalid")
	}
	goal := false
	if len(previous) != 0 {
		if len(previous) != 5 {
			return fmt.Errorf("Auction prior observation has wrong width")
		}
		priorBid, priorOK := new(big.Int).SetString(fmt.Sprint(previous[1]), 10)
		if !priorOK {
			return fmt.Errorf("Auction prior bid is invalid")
		}
		goal = strings.EqualFold(fmt.Sprint(previous[0]), helper.Hex()) &&
			step.To == targetAddress.Hex() && step.Signature == "bid()" && !step.Success &&
			value.Cmp(priorBid) > 0 && actorBalance.Cmp(value) >= 0 &&
			frontrunner == helper && currentBid.Cmp(priorBid) == 0 &&
			bytes.Equal(testChain.State().GetCode(helper), fx.HelperRuntime)
	}
	step.Observe = []any{frontrunner.Hex(), currentBid.String(), auctionBalance.String(), actorBalance.String(), goal}
	var encoded bytes.Buffer
	encoded.Write(common.LeftPadBytes(frontrunner.Bytes(), 32))
	for _, item := range []*big.Int{currentBid, auctionBalance, actorBalance} {
		encoded.Write(item.FillBytes(make([]byte, 32)))
	}
	step.StateDigest = sha256Hex(encoded.Bytes())
	holds, invariant := !goal, true
	step.Goal, step.PropertyHolds, step.InvariantHolds = &goal, &holds, &invariant
	after := testChain.State().IntermediateRoot(false)
	if before != after || step.StateRootBeforeObserver != before.Hex() {
		return fmt.Errorf("Auction observer changed persistent state")
	}
	step.StateRootAfterObserver = after.Hex()
	step.ObserverStateUnchanged = true
	return nil
}

func observeBec(fx *fixture, testChain *chain.TestChain, step *stepRecord, previous []any) error {
	before := testChain.State().IntermediateRoot(false)
	addresses := []common.Address{actor, common.HexToAddress("0x50000"), common.HexToAddress("0x60000")}
	state := make([]any, 0, 5)
	raw := []byte{}
	balances := make([]*big.Int, 0, len(addresses))
	for _, address := range addresses {
		values, result, err := readViewArgs(testChain, fx, "balanceOf", address)
		if err != nil || len(values) != 1 {
			return fmt.Errorf("BEC balanceOf(%s) failed: %v", address.Hex(), err)
		}
		balance, ok := values[0].(*big.Int)
		if !ok || balance.Sign() < 0 || balance.BitLen() > 256 {
			return fmt.Errorf("BEC balanceOf returned invalid uint256")
		}
		balances = append(balances, balance)
		state = append(state, balance.String())
		raw = append(raw, result...)
	}
	values, result, err := readView(testChain, fx, "totalSupply")
	if err != nil || len(values) != 1 {
		return fmt.Errorf("BEC totalSupply failed: %v", err)
	}
	supply, ok := values[0].(*big.Int)
	if !ok || supply.Sign() < 0 || supply.BitLen() > 256 {
		return fmt.Errorf("BEC totalSupply returned invalid uint256")
	}
	state = append(state, supply.String())
	raw = append(raw, result...)
	after := testChain.State().IntermediateRoot(false)
	if before != after || (step.StateRootBeforeObserver != "" && step.StateRootBeforeObserver != before.Hex()) {
		return fmt.Errorf("BEC observer changed or mismatched the persistent state")
	}
	step.StateRootBeforeObserver = before.Hex()
	step.StateRootAfterObserver = after.Hex()
	step.ObserverStateUnchanged = true
	step.StateDigest = sha256Hex(raw)
	combined := new(big.Int).Add(balances[0], balances[1])
	combined.Add(combined, balances[2])
	// A successful transfer to the designated beneficiary is a violation only
	// when the observed balances exceed the unchanged token supply. The first
	// batch call therefore records the created balance; the later transfer
	// proves that the balance is spendable.
	violated := step.Success && step.Signature == "transfer(address,uint256)" &&
		balances[2].Sign() > 0 && combined.Cmp(supply) > 0
	if step.Index > 0 && len(previous) >= 4 && fmt.Sprint(previous[3]) != supply.String() {
		return fmt.Errorf("BEC totalSupply changed during the selected sequence")
	}
	holds, goal, invariant := !violated, violated, true
	step.PropertyHolds, step.Goal, step.InvariantHolds = &holds, &goal, &invariant
	step.Observe = append(state, goal)
	return nil
}

// Missing has a private owner and no getter. Its first storage word is the
// original source's owner field; read it without executing target bytecode.
func observeMissingConstructor(testChain *chain.TestChain, step *stepRecord) error {
	before := testChain.State().IntermediateRoot(false)
	word := testChain.State().GetState(targetAddress, common.Hash{})
	owner := common.BytesToAddress(word.Bytes())
	after := testChain.State().IntermediateRoot(false)
	if before != after || (step.StateRootBeforeObserver != "" && step.StateRootBeforeObserver != before.Hex()) {
		return fmt.Errorf("Missing owner observer changed or mismatched the persistent state")
	}
	goal := owner != (common.Address{})
	holds, invariant := !goal, true
	step.StateRootBeforeObserver = before.Hex()
	step.StateRootAfterObserver = after.Hex()
	step.ObserverStateUnchanged = true
	step.StateDigest = sha256Hex(word.Bytes())
	step.Observe = []any{owner.Hex(), "0", "0", goal}
	step.Goal, step.PropertyHolds, step.InvariantHolds = &goal, &holds, &invariant
	return nil
}

func walletRecorded(testChain *chain.TestChain, who common.Address) *big.Int {
	slot := common.Hash{}
	slot[31] = 1 // balances is the second declared storage field.
	key := crypto.Keccak256Hash(common.LeftPadBytes(who.Bytes(), 32), slot.Bytes())
	return new(big.Int).SetBytes(testChain.State().GetState(targetAddress, key).Bytes())
}

func multiOwnedParent(testChain *chain.TestChain, who common.Address) common.Address {
	slot := common.Hash{}
	slot[31] = 1 // owners mapping is the second declared storage field.
	key := crypto.Keccak256Hash(common.LeftPadBytes(who.Bytes(), 32), slot.Bytes())
	return common.BytesToAddress(testChain.State().GetState(targetAddress, key).Bytes())
}

func observeMultiOwned(testChain *chain.TestChain, step *stepRecord, previous []any) error {
	before := testChain.State().IntermediateRoot(false)
	if !strings.EqualFold(step.From, actor.Hex()) {
		return fmt.Errorf("MultiOwned call uses an unregistered sender")
	}
	root := common.BytesToAddress(testChain.State().GetState(targetAddress, common.Hash{}).Bytes())
	if root != deployer {
		return fmt.Errorf("MultiOwned root differs from deployment owner")
	}
	actorParent := multiOwnedParent(testChain, actor)
	priorActorParent := common.Address{}
	if step.Index > 0 {
		if len(previous) != 4 {
			return fmt.Errorf("MultiOwned prior observation missing")
		}
		priorActorParent = common.HexToAddress(fmt.Sprint(previous[1]))
	}
	argParent := common.Address{}
	if len(step.Arguments) > 0 {
		argParent = multiOwnedParent(testChain, common.HexToAddress(step.Arguments[0]))
	}
	goal := step.Success && step.Signature == "newOwner(address)" && priorActorParent == (common.Address{}) && argParent == actor
	after := testChain.State().IntermediateRoot(false)
	if before != after || (step.StateRootBeforeObserver != "" && step.StateRootBeforeObserver != before.Hex()) {
		return fmt.Errorf("MultiOwned observer changed or mismatched persistent state")
	}
	step.StateRootBeforeObserver, step.StateRootAfterObserver, step.ObserverStateUnchanged = before.Hex(), after.Hex(), true
	step.StateDigest = sha256Hex(append(append(append([]byte{}, common.LeftPadBytes(root.Bytes(), 32)...), common.LeftPadBytes(actorParent.Bytes(), 32)...), common.LeftPadBytes(argParent.Bytes(), 32)...))
	step.Observe = []any{root.Hex(), actorParent.Hex(), argParent.Hex(), goal}
	holds, invariant := !goal, true
	step.PropertyHolds, step.Goal, step.InvariantHolds = &holds, &goal, &invariant
	return nil
}

func observeTokenSale(fx *fixture, testChain *chain.TestChain, step *stepRecord, previous []any) error {
	before := testChain.State().IntermediateRoot(false)
	if !strings.EqualFold(step.From, actor.Hex()) {
		return fmt.Errorf("TokenSale call uses an unregistered sender")
	}
	values, _, err := readViewArgs(testChain, fx, "balanceOf", actor)
	if err != nil || len(values) != 1 {
		return fmt.Errorf("TokenSale balanceOf observer failed: %v", err)
	}
	tokens, ok := values[0].(*big.Int)
	if !ok || tokens.Sign() < 0 {
		return fmt.Errorf("TokenSale balanceOf is not uint256")
	}
	contractBalance := testChain.State().GetBalance(targetAddress).ToBig()
	paid, payout := new(big.Int), new(big.Int)
	priorBalance := new(big.Int)
	if fx.ConstructorWei != nil {
		priorBalance.Set(fx.ConstructorWei)
	}
	if step.Index > 0 {
		if len(previous) != 5 {
			return fmt.Errorf("TokenSale previous observation missing")
		}
		for index, output := range []*big.Int{paid, payout, priorBalance} {
			value, ok := new(big.Int).SetString(fmt.Sprint(previous[index+1]), 10)
			if !ok || value.Sign() < 0 {
				return fmt.Errorf("TokenSale previous accounting value invalid")
			}
			output.Set(value)
		}
	}
	if step.Success && step.Signature == "buy(uint256)" {
		value, ok := new(big.Int).SetString(step.Value, 10)
		if !ok || value.Sign() < 0 {
			return fmt.Errorf("TokenSale buy value invalid")
		}
		paid.Add(paid, value)
	}
	if step.Success && step.Signature == "sell(uint256)" {
		if contractBalance.Cmp(priorBalance) > 0 {
			return fmt.Errorf("TokenSale sell unexpectedly raised contract balance")
		}
		payout.Add(payout, new(big.Int).Sub(priorBalance, contractBalance))
	}
	price := big.NewInt(1_000_000_000_000_000_000)
	liability := new(big.Int).Add(new(big.Int).Mul(tokens, price), payout)
	goal := liability.Cmp(paid) > 0
	after := testChain.State().IntermediateRoot(false)
	if before != after || (step.StateRootBeforeObserver != "" && step.StateRootBeforeObserver != before.Hex()) {
		return fmt.Errorf("TokenSale observer changed or mismatched persistent state")
	}
	step.StateRootBeforeObserver, step.StateRootAfterObserver, step.ObserverStateUnchanged = before.Hex(), after.Hex(), true
	step.StateDigest = sha256Hex(append(append(append(append([]byte{}, common.LeftPadBytes(tokens.Bytes(), 32)...), common.LeftPadBytes(paid.Bytes(), 32)...), common.LeftPadBytes(payout.Bytes(), 32)...), common.LeftPadBytes(contractBalance.Bytes(), 32)...))
	step.Observe = []any{tokens.String(), paid.String(), payout.String(), contractBalance.String(), goal}
	holds, invariant := !goal, true
	step.PropertyHolds, step.Goal, step.InvariantHolds = &holds, &goal, &invariant
	return nil
}

func observeTimeLock(testChain *chain.TestChain, step *stepRecord, previous []any, requireFunded bool) error {
	before := testChain.State().IntermediateRoot(false)
	if !strings.EqualFold(step.From, actor.Hex()) {
		return fmt.Errorf("TimeLock call uses an unregistered sender")
	}
	deadline := walletRecorded(testChain, actor) // lockTime is mapping storage slot 1.
	key := crypto.Keccak256Hash(common.LeftPadBytes(actor.Bytes(), 32), common.Hash{}.Bytes())
	balance := new(big.Int).SetBytes(testChain.State().GetState(targetAddress, key).Bytes())
	contractBalance := testChain.State().GetBalance(targetAddress)
	if contractBalance == nil {
		return fmt.Errorf("TimeLock balance unavailable")
	}
	previousDeadline := new(big.Int)
	previousBalance := new(big.Int)
	if step.Index > 0 {
		if len(previous) != 4 {
			return fmt.Errorf("TimeLock prior observation missing")
		}
		var ok bool
		previousDeadline, ok = new(big.Int).SetString(fmt.Sprint(previous[0]), 10)
		if !ok {
			return fmt.Errorf("TimeLock prior deadline invalid")
		}
		previousBalance, ok = new(big.Int).SetString(fmt.Sprint(previous[1]), 10)
		if !ok || previousBalance.Sign() < 0 {
			return fmt.Errorf("TimeLock prior balance invalid")
		}
	}
	goal := step.Success && step.Signature == "increaseLockTime(uint256)" && deadline.Cmp(previousDeadline) < 0
	if requireFunded {
		goal = goal && previousBalance.Sign() > 0 && balance.Sign() > 0
	}
	after := testChain.State().IntermediateRoot(false)
	if before != after || (step.StateRootBeforeObserver != "" && step.StateRootBeforeObserver != before.Hex()) {
		return fmt.Errorf("TimeLock observer changed or mismatched persistent state")
	}
	step.StateRootBeforeObserver, step.StateRootAfterObserver, step.ObserverStateUnchanged = before.Hex(), after.Hex(), true
	step.StateDigest = sha256Hex(append(append(append([]byte{}, common.LeftPadBytes(deadline.Bytes(), 32)...), common.LeftPadBytes(balance.Bytes(), 32)...), common.LeftPadBytes(contractBalance.Bytes(), 32)...))
	step.Observe = []any{deadline.String(), balance.String(), contractBalance.String(), goal}
	holds, invariant := !goal, true
	step.PropertyHolds, step.Goal, step.InvariantHolds = &holds, &goal, &invariant
	return nil
}

func observeWallet04(testChain *chain.TestChain, step *stepRecord, previous []any) error {
	before := testChain.State().IntermediateRoot(false)
	other := common.HexToAddress("0x50000")
	a := walletRecorded(testChain, actor)
	b := walletRecorded(testChain, other)
	contractBalance := testChain.State().GetBalance(targetAddress)
	if contractBalance == nil {
		return fmt.Errorf("Wallet04 target balance unavailable")
	}
	actorBefore := big.NewInt(0)
	if step.Index > 0 {
		if len(previous) < 3 {
			return fmt.Errorf("Wallet04 previous state is missing")
		}
		index := 0
		if strings.EqualFold(step.From, other.Hex()) {
			index = 1
		} else if !strings.EqualFold(step.From, actor.Hex()) {
			return fmt.Errorf("Wallet04 call uses an unregistered sender")
		}
		var ok bool
		actorBefore, ok = new(big.Int).SetString(fmt.Sprint(previous[index]), 10)
		if !ok {
			return fmt.Errorf("Wallet04 previous recorded balance is invalid")
		}
	}
	violated := false
	if step.Success && step.Signature == "withdraw(uint256)" {
		if len(step.Arguments) != 1 {
			return fmt.Errorf("Wallet04 withdrawal lacks its amount")
		}
		amount, ok := new(big.Int).SetString(step.Arguments[0], 10)
		if !ok {
			return fmt.Errorf("Wallet04 withdrawal amount is invalid")
		}
		violated = amount.Cmp(actorBefore) > 0
	}
	after := testChain.State().IntermediateRoot(false)
	if before != after || (step.StateRootBeforeObserver != "" && step.StateRootBeforeObserver != before.Hex()) {
		return fmt.Errorf("Wallet04 observer changed or mismatched persistent state")
	}
	step.StateRootBeforeObserver = before.Hex()
	step.StateRootAfterObserver = after.Hex()
	step.ObserverStateUnchanged = true
	step.StateDigest = sha256Hex(append(append(append([]byte{}, common.LeftPadBytes(a.Bytes(), 32)...), common.LeftPadBytes(b.Bytes(), 32)...), common.LeftPadBytes(contractBalance.Bytes(), 32)...))
	step.Observe = []any{a.String(), b.String(), contractBalance.String(), violated}
	holds, invariant := !violated, true
	step.PropertyHolds, step.Goal, step.InvariantHolds = &holds, &violated, &invariant
	return nil
}

func observeWallet02(testChain *chain.TestChain, step *stepRecord, previous []any) error {
	before := testChain.State().IntermediateRoot(false)
	other := common.HexToAddress("0x50000")
	credit := [2]*big.Int{walletRecorded(testChain, actor), walletRecorded(testChain, other)}
	contractBalance := testChain.State().GetBalance(targetAddress)
	if contractBalance == nil {
		return fmt.Errorf("Wallet02 target balance unavailable")
	}
	paid := [2]*big.Int{new(big.Int), new(big.Int)}
	deposited := [2]*big.Int{new(big.Int), new(big.Int)}
	priorCredit := [2]*big.Int{new(big.Int), new(big.Int)}
	if step.Index > 0 {
		if len(previous) != 8 {
			return fmt.Errorf("Wallet02 prior ledger is missing")
		}
		for i, index := range []int{0, 1, 4, 5, 6, 7} {
			value, ok := new(big.Int).SetString(fmt.Sprint(previous[index]), 10)
			if !ok {
				return fmt.Errorf("Wallet02 prior ledger item %d is invalid", index)
			}
			switch i {
			case 0, 1:
				priorCredit[i] = value
			case 2, 3:
				paid[i-2] = value
			case 4, 5:
				deposited[i-4] = value
			}
		}
	}
	caller := 0
	if strings.EqualFold(step.From, other.Hex()) {
		caller = 1
	} else if !strings.EqualFold(step.From, actor.Hex()) {
		return fmt.Errorf("Wallet02 call uses an unregistered sender")
	}
	if step.Success {
		switch step.Signature {
		case "deposit()":
			value, ok := new(big.Int).SetString(step.Value, 10)
			if !ok || value.Sign() < 0 {
				return fmt.Errorf("Wallet02 deposit value invalid")
			}
			deposited[caller].Add(deposited[caller], value)
		case "refund()":
			paid[caller].Add(paid[caller], priorCredit[caller])
		case "withdraw(uint256)":
			if len(step.Arguments) != 1 {
				return fmt.Errorf("Wallet02 withdrawal amount missing")
			}
			amount, ok := new(big.Int).SetString(step.Arguments[0], 10)
			if !ok || amount.Sign() < 0 || amount.BitLen() > 256 {
				return fmt.Errorf("Wallet02 withdrawal amount invalid")
			}
			paid[caller].Add(paid[caller], amount)
		}
	}
	goal := paid[0].Cmp(deposited[0]) > 0 || paid[1].Cmp(deposited[1]) > 0
	after := testChain.State().IntermediateRoot(false)
	if before != after || (step.StateRootBeforeObserver != "" && step.StateRootBeforeObserver != before.Hex()) {
		return fmt.Errorf("Wallet02 observer changed or mismatched state")
	}
	step.StateRootBeforeObserver, step.StateRootAfterObserver, step.ObserverStateUnchanged = before.Hex(), after.Hex(), true
	step.StateDigest = sha256Hex(append(append(append([]byte{}, common.LeftPadBytes(credit[0].Bytes(), 32)...), common.LeftPadBytes(credit[1].Bytes(), 32)...), common.LeftPadBytes(contractBalance.Bytes(), 32)...))
	step.Observe = []any{credit[0].String(), credit[1].String(), contractBalance.String(), goal, paid[0].String(), paid[1].String(), deposited[0].String(), deposited[1].String()}
	holds, invariant := !goal, true
	step.PropertyHolds, step.Goal, step.InvariantHolds = &holds, &goal, &invariant
	return nil
}

func observeNameRegistrar(fx *fixture, testChain *chain.TestChain, step *stepRecord) error {
	before := testChain.State().IntermediateRoot(false)
	word := testChain.State().GetState(targetAddress, common.Hash{})
	values, _, err := readView(testChain, fx, "unlocked")
	if err != nil || len(values) != 1 {
		return fmt.Errorf("NameRegistrar unlocked getter failed: %v", err)
	}
	unlocked, ok := values[0].(bool)
	if !ok {
		return fmt.Errorf("NameRegistrar unlocked getter did not return bool")
	}
	if unlocked != (word[31] != 0) {
		return fmt.Errorf("NameRegistrar getter differs from independent slot-zero flag")
	}
	after := testChain.State().IntermediateRoot(false)
	if before != after || (step.StateRootBeforeObserver != "" && step.StateRootBeforeObserver != before.Hex()) {
		return fmt.Errorf("NameRegistrar observer changed or mismatched state")
	}
	step.StateRootBeforeObserver = before.Hex()
	step.StateRootAfterObserver = after.Hex()
	step.ObserverStateUnchanged = true
	step.StateDigest = sha256Hex(word.Bytes())
	step.Observe = []any{word.Hex(), "0", "0", unlocked}
	holds, invariant := !unlocked, true
	step.PropertyHolds, step.Goal, step.InvariantHolds = &holds, &unlocked, &invariant
	return nil
}

func externalFibonacciProperty(previous []any, start, result *big.Int, step *stepRecord) (bool, error) {
	preStart, preResult := big.NewInt(0), big.NewInt(0)
	if step.Index > 0 {
		if len(previous) < 2 {
			return false, fmt.Errorf("external Fibonacci prior state is missing")
		}
		var ok bool
		preStart, ok = new(big.Int).SetString(fmt.Sprint(previous[0]), 10)
		if !ok {
			return false, fmt.Errorf("invalid prior Fibonacci start")
		}
		preResult, ok = new(big.Int).SetString(fmt.Sprint(previous[1]), 10)
		if !ok {
			return false, fmt.Errorf("invalid prior Fibonacci result")
		}
	}
	if len(step.Arguments) != 1 {
		return false, fmt.Errorf("external Fibonacci call needs one uint256")
	}
	arg, ok := new(big.Int).SetString(step.Arguments[0], 10)
	if !ok || arg.Sign() < 0 || arg.BitLen() > 256 {
		return false, fmt.Errorf("invalid Fibonacci argument")
	}
	if !step.Success {
		if start.Cmp(preStart) != 0 || result.Cmp(preResult) != 0 {
			return false, fmt.Errorf("reverted Fibonacci call changed state")
		}
		return true, nil
	}
	switch step.Signature {
	case "setStart(uint256)":
		if start.Cmp(arg) != 0 || result.Cmp(preResult) != 0 {
			return false, fmt.Errorf("setStart changed unexpected Fibonacci state")
		}
		return true, nil
	case "setFibonacci(uint256)":
		if start.Cmp(preStart) != 0 {
			return false, fmt.Errorf("setFibonacci changed start")
		}
		if !arg.IsUint64() || arg.Uint64() > 1024 {
			return false, fmt.Errorf("successful Fibonacci call exceeds independent arithmetic bound")
		}
		modulus := new(big.Int).Lsh(big.NewInt(1), 256)
		older := new(big.Int).Set(start)
		newer := new(big.Int).Add(start, big.NewInt(1))
		newer.Mod(newer, modulus)
		for i := uint64(2); i <= arg.Uint64(); i++ {
			next := new(big.Int).Add(older, newer)
			next.Mod(next, modulus)
			older, newer = newer, next
		}
		expected := older
		if arg.Sign() != 0 {
			expected = newer
		}
		if result.Cmp(expected) != 0 {
			return false, fmt.Errorf("Fibonacci result differs from independent recurrence")
		}
		return result.Cmp(start) >= 0, nil
	default:
		return false, fmt.Errorf("unsupported Fibonacci call %s", step.Signature)
	}
}

func externalMonotonicProperty(before, after string, step *stepRecord) (bool, error) {
	pre, ok := new(big.Int).SetString(before, 10)
	if !ok || pre.Sign() < 0 || pre.BitLen() > 256 {
		return false, fmt.Errorf("invalid external pre-count")
	}
	post, ok := new(big.Int).SetString(after, 10)
	if !ok || post.Sign() < 0 || post.BitLen() > 256 {
		return false, fmt.Errorf("invalid external post-count")
	}
	if len(step.Arguments) != 1 {
		return false, fmt.Errorf("external monotonic call requires one argument")
	}
	argument, ok := new(big.Int).SetString(step.Arguments[0], 10)
	if !ok || argument.Sign() < 0 || argument.BitLen() > 256 {
		return false, fmt.Errorf("external monotonic argument is not uint256")
	}
	if !step.Success {
		if post.Cmp(pre) != 0 {
			return false, fmt.Errorf("reverted external call changed count")
		}
		return true, nil
	}
	modulus := new(big.Int).Lsh(big.NewInt(1), 256)
	expected := new(big.Int).Set(pre)
	switch step.Signature {
	case "overflowaddtostate(uint256)":
		expected.Add(expected, argument)
	case "underflowtostate(uint256)":
		expected.Sub(expected, argument)
	default:
		return false, fmt.Errorf("unsupported monotonic call %s", step.Signature)
	}
	expected.Mod(expected, modulus)
	if expected.Cmp(post) != 0 {
		return false, fmt.Errorf("external arithmetic post-count differs from call effect")
	}
	if step.Signature == "overflowaddtostate(uint256)" {
		return post.Cmp(pre) >= 0, nil
	}
	return post.Cmp(pre) <= 0, nil
}

func (spec externalTarget) compilerLabel() string {
	if spec.Solc == "0.8.36" {
		return "solc 0.8.36+commit.8a079791"
	}
	return "solc 0.4.26+commit.4563c3fc"
}

func externalProperty(propertyID, count string, success bool, signature string) (bool, error) {
	value, ok := new(big.Int).SetString(count, 10)
	if !ok {
		return false, fmt.Errorf("external count is not decimal")
	}
	initial := big.NewInt(1)
	switch propertyID {
	case "count_after_subtraction_at_most_initial":
		if success && signature == "run(uint256)" && value.Cmp(initial) > 0 {
			return false, nil
		}
		return true, nil
	case "local_arithmetic_preserves_count":
		if success && signature == "run(uint256)" && value.Cmp(initial) != 0 {
			return false, nil
		}
		return true, nil
	default:
		return false, fmt.Errorf("unsupported external property %q", propertyID)
	}
}

func externalCalldata(fx *fixture, signature string, argument *big.Int) ([]byte, error) {
	return externalCalldataNamed(fx, signature, argument, nil)
}

// externalCalldataNamed preserves the legacy address transport used by frozen
// Stage 1 records. New v2 requests use externalCalldataInputs.
func externalCalldataNamed(fx *fixture, signature string, argument *big.Int, named []string) ([]byte, error) {
	return externalCalldataInputs(fx, signature, argument, named, nil)
}

func externalCalldataInputs(fx *fixture, signature string, argument *big.Int, named []string, inputs []typedABIInput) ([]byte, error) {
	if !fx.Allowed[signature] {
		return nil, fmt.Errorf("signature %s is not allowed", signature)
	}
	method, err := methodBySignature(fx, signature)
	if err != nil {
		return nil, err
	}
	var values []any
	if inputs != nil {
		values, err = parseTypedABIInputs(method, inputs)
	} else if fx.Spec != nil {
		values, err = specInputValues(method, argument, named, nil)
	} else {
		values, err = externalInputValues(fx, signature, argument)
	}
	if err != nil {
		return nil, err
	}
	packed, err := method.Inputs.Pack(values...)
	if err != nil {
		return nil, err
	}
	return append(append([]byte{}, method.ID...), packed...), nil
}

func externalInputValues(fx *fixture, signature string, argument *big.Int) ([]any, error) {
	if fx.ID == "bec_batchoverflow" {
		if argument == nil || argument.Sign() < 0 || argument.BitLen() > 256 {
			return nil, fmt.Errorf("BEC call needs one uint256")
		}
		switch signature {
		case "batchTransfer(address[],uint256)":
			return []any{[]common.Address{actor, common.HexToAddress("0x50000")}, argument}, nil
		case "transfer(address,uint256)":
			return []any{common.HexToAddress("0x60000"), argument}, nil
		case "approve(address,uint256)":
			return []any{common.HexToAddress("0x50000"), argument}, nil
		}
		return nil, fmt.Errorf("unsupported BEC call %s", signature)
	}
	method, err := methodBySignature(fx, signature)
	if err != nil {
		return nil, err
	}
	if len(method.Inputs) == 0 && argument == nil {
		return nil, nil
	}
	if len(method.Inputs) == 1 && method.Inputs[0].Type.String() == "uint256" && argument != nil && argument.Sign() >= 0 && argument.BitLen() <= 256 {
		return []any{argument}, nil
	}
	return nil, fmt.Errorf("signature %s requires zero or one uint256", signature)
}

func methodBySignature(fx *fixture, signature string) (abi.Method, error) {
	for _, method := range fx.ABI.Methods {
		if method.Sig == signature {
			return method, nil
		}
	}
	return abi.Method{}, fmt.Errorf("ABI has no %s", signature)
}

type externalStep struct {
	Signature string `json:"signature"`
	Argument  string `json:"argument,omitempty"`
}

type externalReplayRequest struct {
	Steps []externalStep `json:"steps"`
	// Inputs carries every v2 argument in step and ABI order. Each item names
	// its canonical ABI type, preventing a solver output from being decoded as
	// a different shape.
	Inputs [][]typedABIInput `json:"inputs,omitempty"`
	// Addresses is retained solely for frozen Stage 1 replay compatibility.
	Addresses [][]string `json:"addresses,omitempty"`
}

func setupExternalERC20(fx *fixture, testChain *chain.TestChain) error {
	if fx.ERC20Contract == "" || fx.ERC20TotalSupply == nil || !fx.ERC20ApproveTarget {
		return fmt.Errorf("generic ERC20 fixture is incomplete")
	}
	constructor, err := fx.ERC20ABI.Constructor.Inputs.Pack(fx.ERC20TotalSupply)
	if err != nil {
		return fmt.Errorf("pack generic ERC20 constructor: %w", err)
	}
	init := append(append([]byte(nil), fx.ERC20Init...), constructor...)
	deploymentNonce := uint64(1)
	if fx.HelperContract != "" {
		deploymentNonce++
	}
	if crypto.CreateAddress(deployer, deploymentNonce) != fx.ERC20Address {
		return fmt.Errorf("generic ERC20 deployment address differs from the pinned address")
	}
	if err := commitExternal(testChain, deployer, nil, init, deploymentNonce); err != nil {
		return err
	}
	block := testChain.Head()
	if len(block.MessageResults) == 0 || block.MessageResults[len(block.MessageResults)-1].Receipt.Status != gethTypes.ReceiptStatusSuccessful {
		return fmt.Errorf("generic ERC20 deployment reverted")
	}
	if !bytes.Equal(testChain.State().GetCode(fx.ERC20Address), fx.ERC20Runtime) {
		return fmt.Errorf("generic ERC20 runtime differs from the pinned artifact")
	}
	approval, err := fx.ERC20ABI.Pack("approve", targetAddress, fx.ERC20TotalSupply)
	if err != nil {
		return fmt.Errorf("pack generic ERC20 approval: %w", err)
	}
	if err := commitExternal(testChain, deployer, &fx.ERC20Address, approval, deploymentNonce+1); err != nil {
		return err
	}
	block = testChain.Head()
	if len(block.MessageResults) == 0 || block.MessageResults[len(block.MessageResults)-1].Receipt.Status != gethTypes.ReceiptStatusSuccessful {
		return fmt.Errorf("generic ERC20 approval reverted")
	}
	values, err := readExternalAt(testChain, fx.ERC20ABI, fx.ERC20Address, "allowance", deployer, targetAddress)
	if err != nil || len(values) != 1 {
		return fmt.Errorf("generic ERC20 allowance check failed: %v", err)
	}
	allowance, ok := values[0].(*big.Int)
	if !ok || allowance.Cmp(fx.ERC20TotalSupply) != 0 {
		return fmt.Errorf("generic ERC20 approval differs from the frozen total supply")
	}
	return nil
}

func replayExternal(fx *fixture, inputPath, outputPath string) error {
	if !fx.External {
		return fmt.Errorf("replay-external requires an external scenario")
	}
	raw, err := os.ReadFile(inputPath)
	if err != nil {
		return err
	}
	var request externalReplayRequest
	if err := json.Unmarshal(raw, &request); err != nil {
		return err
	}
	if len(request.Steps) < 1 || len(request.Steps) > 5 {
		return fmt.Errorf("external replay requires 1..5 calls")
	}
	if request.Inputs != nil && len(request.Inputs) != len(request.Steps) {
		return fmt.Errorf("typed external replay must carry one input row per step")
	}
	if len(request.Addresses) > len(request.Steps) {
		return fmt.Errorf("external replay has legacy address rows without matching steps")
	}
	config, err := chainconfig.DefaultTestChainConfig()
	if err != nil {
		return err
	}
	config.CheatCodeConfig.CheatCodesEnabled = false
	config.CodeSizeCheckDisabled = false
	config.SkipAccountChecks = false
	balance := new(uint256.Int).Lsh(uint256.NewInt(1), 100)
	allocation := gethTypes.GenesisAlloc{
		deployer: {Balance: balance.ToBig()},
		actor:    {Balance: balance.ToBig()},
	}
	testChain, err := chain.NewTestChain(context.Background(), allocation, config)
	if err != nil {
		return err
	}
	defer testChain.Close()
	testChain.BlockGasLimit = 12500000
	var meter *senderPayoutMeter
	if fx.Spec != nil && fx.Spec.Observer.Kind == "payout_not_above_deposit" {
		meter = newSenderPayoutMeter(fx.Spec.Senders)
		testChain.AddTracer(&chain.TestChainTracer{
			Tracer: &tracers.Tracer{Hooks: meter.hooks()},
			CaptureTxEndSetAdditionalResults: func(result *chainTypes.MessageResults) {
				result.AdditionalResults[senderPayoutKey] = meter.reading()
			},
		}, true, false)
	}
	init := fx.Init
	if fx.Spec != nil {
		suffix, err := specConstructorSuffix(fx)
		if err != nil {
			return err
		}
		init = append(append([]byte(nil), fx.Init...), suffix...)
	}
	if err := commitExternal(testChain, deployer, nil, init, 0); err != nil {
		return err
	}
	if crypto.CreateAddress(deployer, 0) != targetAddress {
		return fmt.Errorf("external deployment address differs from the fixed target")
	}
	if !bytes.Equal(testChain.State().GetCode(targetAddress), fx.Runtime) {
		return fmt.Errorf("deployed runtime differs from the pinned artifact")
	}
	if fx.ERC20Contract != "" {
		if err := setupExternalERC20(fx, testChain); err != nil {
			return err
		}
	}
	if fx.Spec != nil && fx.ConstructorWei != nil && fx.ConstructorWei.Sign() > 0 {
		if err := forceSendFunds(fx, testChain); err != nil {
			return err
		}
	}
	steps := []stepRecord{}
	for index, item := range request.Steps {
		var argument *big.Int
		if item.Argument != "" {
			parsed, ok := new(big.Int).SetString(item.Argument, 10)
			if !ok || parsed.Sign() < 0 || parsed.BitLen() > 256 {
				return fmt.Errorf("step %d argument is not a uint256", index)
			}
			argument = parsed
		}
		var named []string
		var inputs []typedABIInput
		if fx.Spec != nil && index < len(request.Addresses) {
			named = request.Addresses[index]
		}
		if request.Inputs != nil {
			if request.Inputs[index] == nil {
				return fmt.Errorf("step %d has a null typed input row", index)
			}
			inputs = request.Inputs[index]
		}
		data, err := externalCalldataInputs(fx, item.Signature, argument, named, inputs)
		if err != nil {
			return err
		}
		if err := commitExternal(testChain, actor, &targetAddress, data, uint64(index)); err != nil {
			return err
		}
		block := testChain.Head()
		result := block.MessageResults[len(block.MessageResults)-1]
		method, err := fx.ABI.MethodById(data)
		if err != nil {
			return err
		}
		decoded, err := method.Inputs.Unpack(data[4:])
		if err != nil {
			return err
		}
		arguments := make([]string, len(decoded))
		for i, value := range decoded {
			arguments[i] = fmt.Sprint(value)
		}
		step := stepRecord{
			Index: index, From: actor.Hex(), To: targetAddress.Hex(), Nonce: uint64(index),
			Value: "0", Calldata: "0x" + hex.EncodeToString(data), Signature: method.Sig,
			Arguments: arguments, Success: result.ExecutionResult.Err == nil && result.Receipt.Status == 1,
			BlockNumber: block.Header.Number.Uint64(), BlockTimestamp: block.Header.Time,
			GasUsed: result.Receipt.GasUsed, ReturnData: "0x" + hex.EncodeToString(result.ExecutionResult.Return()),
			CoverageDigest: "external-replay-not-a-fuzzer-prefix", CumulativeCoverageDigest: "external-replay-not-a-fuzzer-prefix",
		}
		step.Status = "success"
		if !step.Success {
			step.Status = "revert"
		}
		step.SenderPayoutWei, _ = result.AdditionalResults[senderPayoutKey].(string)
		var previous []any
		var ledger map[string]string
		if len(steps) > 0 {
			previous = steps[len(steps)-1].Observe
			ledger = steps[len(steps)-1].Ledger
		}
		if err := observeExternal(fx, testChain, &step, previous, ledger); err != nil {
			return err
		}
		steps = append(steps, step)
	}
	report := map[string]any{
		"schema_version": 1, "mode": "external_direct_replay", "fixture": fx.ID,
		"contract": fx.Contract, "property_id": fx.PropertyID, "repaired_counterpart": "none",
		"observer": fx.Getter + "()", "observer_mutates_state": false,
		"fuzzer_prefix": false, "target": targetAddress.Hex(), "actor": actor.Hex(),
		"deployer": deployer.Hex(), "source_sha256": sha256Hex(mustRead(fx.SourcePath)),
		"init_bytecode_sha256": sha256Hex(fx.Init), "runtime_bytecode_sha256": sha256Hex(fx.Runtime),
		"compiler": externalCompilerLabel(fx), "optimizer": false, "evm_version": externalEVMVersion(fx),
		"chain_rule": "medusa-v1.5.1 TestChain with Shanghai time 0",
		"steps":      steps,
	}
	if fx.ERC20Contract != "" {
		report["erc20"] = map[string]any{
			"address": fx.ERC20Address.Hex(), "contract": fx.ERC20Contract,
			"total_supply": fx.ERC20TotalSupply.String(), "approved_target": targetAddress.Hex(),
			"source_sha256": sha256Hex(mustRead(fx.ERC20SourcePath)),
			"init_sha256":   sha256Hex(fx.ERC20Init), "runtime_sha256": sha256Hex(fx.ERC20Runtime),
		}
	}
	return writeJSON(outputPath, report)
}

func commitExternal(testChain *chain.TestChain, from common.Address, to *common.Address, data []byte, nonce uint64) error {
	if _, err := testChain.PendingBlockCreate(); err != nil {
		return err
	}
	message := calls.NewCallMessage(from, to, nonce, big.NewInt(0), 4000000, big.NewInt(1), big.NewInt(1), big.NewInt(1), data)
	if err := testChain.PendingBlockAddTx(message.ToCoreMessage()); err != nil {
		return err
	}
	return testChain.PendingBlockCommit()
}

func mustRead(path string) []byte {
	data, err := os.ReadFile(path)
	if err != nil {
		panic(err)
	}
	return data
}

func externalSequence(fx *fixture, callsData [][]byte) calls.CallSequence {
	sequence := make(calls.CallSequence, len(callsData))
	for index, data := range callsData {
		message := calls.NewCallMessage(actor, &targetAddress, uint64(index), big.NewInt(0), 12500000, big.NewInt(1), big.NewInt(0), big.NewInt(0), data)
		sequence[index] = calls.NewCallSequenceElement(nil, message, 0, 0)
	}
	return sequence
}
