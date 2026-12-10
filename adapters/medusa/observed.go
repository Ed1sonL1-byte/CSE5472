package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/crytic/medusa-geth/common"
	"github.com/crytic/medusa-geth/core/tracing"
	"github.com/crytic/medusa-geth/crypto"
	"github.com/crytic/medusa-geth/eth/tracers"
	"github.com/crytic/medusa/chain"
	chainTypes "github.com/crytic/medusa/chain/types"
	"github.com/crytic/medusa/compilation/platforms"
	compilationTypes "github.com/crytic/medusa/compilation/types"
	"github.com/crytic/medusa/fuzzing"
	"github.com/crytic/medusa/fuzzing/calls"
	"github.com/crytic/medusa/fuzzing/config"
	"github.com/crytic/medusa/fuzzing/coverage"
	"github.com/crytic/medusa/fuzzing/executiontracer"
	"github.com/crytic/medusa/fuzzing/valuegeneration"
	"github.com/rs/zerolog"
)

type runOptions struct {
	Output, CorpusDir, LineageOutput, EventOutput, CompletionOutput        string
	Seed                                                                   int64
	Tests, MaxSteps                                                        int
	Timeout, FlushDelay                                                    time.Duration
	Observe, Campaign, RecordLineage, Compact, External, ExternalMutations bool
}

type stepRecord struct {
	Index                      int               `json:"index"`
	From                       string            `json:"from"`
	To                         string            `json:"to"`
	Nonce                      uint64            `json:"nonce"`
	Value                      string            `json:"value"`
	Calldata                   string            `json:"calldata"`
	Signature                  string            `json:"signature"`
	Arguments                  []string          `json:"arguments"`
	Status                     string            `json:"status"`
	Success                    bool              `json:"success"`
	BlockNumber                uint64            `json:"block_number"`
	BlockTimestamp             uint64            `json:"block_timestamp"`
	GasUsed                    uint64            `json:"gas_used"`
	ReturnData                 string            `json:"return_data"`
	Observe                    []any             `json:"observe"`
	Goal                       *bool             `json:"goal"`
	InvariantHolds             *bool             `json:"invariant_holds"`
	PropertyHolds              *bool             `json:"property_holds,omitempty"`
	ReentryMaxDepth            string            `json:"reentry_max_depth,omitempty"`
	ReentryCallbackCount       string            `json:"reentry_callback_count,omitempty"`
	SenderPayoutWei            string            `json:"sender_payout_wei,omitempty"`
	Ledger                     map[string]string `json:"generic_ledger,omitempty"`
	ExternalCountBefore        string            `json:"external_count_before,omitempty"`
	ExternalArray              *[]string         `json:"external_array,omitempty"`
	StateDigest                string            `json:"state_digest_sha256,omitempty"`
	StateRootBeforeObserver    string            `json:"state_root_before_observer"`
	StateRootAfterObserver     string            `json:"state_root_after_observer"`
	ObserverStateUnchanged     bool              `json:"observer_state_unchanged"`
	CoverageBranches           uint64            `json:"coverage_branches"`
	CumulativeCoverageBranches uint64            `json:"cumulative_coverage_branches"`
	CoverageDigest             string            `json:"coverage_digest_sha256"`
	CumulativeCoverageDigest   string            `json:"cumulative_coverage_digest_sha256"`
	CoverageMarkers            []string          `json:"coverage_markers"`
	CumulativeCoverageMarkers  []string          `json:"cumulative_coverage_markers"`
	CoverageMarkerHits         map[string]uint64 `json:"coverage_marker_hits"`
	CumulativeCoverageHits     map[string]uint64 `json:"cumulative_coverage_marker_hits"`
}

type sequenceRecord struct {
	SequenceIndex     int            `json:"sequence_index"`
	Origin            string         `json:"origin"`
	SourceNativePath  string         `json:"source_native_path,omitempty"`
	NativePath        string         `json:"native_path"`
	NativeDigest      string         `json:"native_digest"`
	MedusaHash        string         `json:"medusa_hash"`
	Steps             []stepRecord   `json:"steps"`
	Complete          bool           `json:"is_complete_sequence"`
	Replayed          bool           `json:"replayed_by_medusa"`
	Admitted          bool           `json:"admitted_for_mutation"`
	AdmissionStatus   string         `json:"admission_status"`
	AdmissionEvidence map[string]any `json:"admission_evidence,omitempty"`
}

type runReport struct {
	SchemaVersion       int                `json:"schema_version"`
	AdapterVersion      string             `json:"adapter_version"`
	MedusaVersion       string             `json:"medusa_version"`
	GoVersion           string             `json:"go_version"`
	Fixture             string             `json:"fixture"`
	Mode                string             `json:"mode"`
	Seed                int64              `json:"seed"`
	RNGStrategy         string             `json:"rng_strategy"`
	ObserverEnabled     bool               `json:"observer_enabled"`
	WorkerCount         int                `json:"worker_count"`
	MaxSteps            int                `json:"max_steps"`
	CompletedSequences  int                `json:"completed_sequences"`
	ImportedSequences   int                `json:"imported_sequences"`
	TimedOut            bool               `json:"timed_out"`
	Status              string             `json:"status"`
	Error               string             `json:"error,omitempty"`
	CorpusDirectory     string             `json:"corpus_directory"`
	Deployment          map[string]any     `json:"deployment"`
	Build               map[string]any     `json:"build"`
	ConfigPath          string             `json:"config_path"`
	Sequences           []*sequenceRecord  `json:"sequences"`
	CoverageBranches    uint64             `json:"coverage_branches"`
	CoverageDigest      string             `json:"coverage_digest_sha256"`
	ElapsedSeconds      float64            `json:"elapsed_seconds"`
	GeneratorConfig     map[string]any     `json:"generator_config,omitempty"`
	StartupReplays      int                `json:"startup_replays"`
	NewSequences        int                `json:"new_sequences"`
	MutationSequences   int                `json:"mutation_sequences"`
	LineagePath         string             `json:"lineage_path,omitempty"`
	Lineage             []lineageRecord    `json:"lineage,omitempty"`
	LineageEnabled      bool               `json:"lineage_enabled"`
	CoverageMarkers     []string           `json:"coverage_markers"`
	CoverageMarkerHits  map[string]uint64  `json:"coverage_marker_hits"`
	NativeTiming        map[string]float64 `json:"native_timing_seconds,omitempty"`
	OnlineTiming        map[string]float64 `json:"online_timing_seconds,omitempty"`
	StopReason          string             `json:"stop_reason,omitempty"`
	SequenceSafetyLimit int                `json:"sequence_safety_limit,omitempty"`
	CompactEvents       map[string]any     `json:"compact_events,omitempty"`
	CompletionPath      string             `json:"completion_path,omitempty"`
}

type importedSequence struct {
	Path, Hash, Identity string
	Length               int
}

type lineageRecord struct {
	GenerationID      uint64   `json:"generation_id"`
	SequenceIndex     int      `json:"sequence_index"`
	Kind              string   `json:"kind"`
	Strategy          string   `json:"strategy"`
	ParentHashes      []string `json:"parent_hashes"`
	ParentIdentities  []string `json:"parent_identity_hashes,omitempty"`
	OutputHash        string   `json:"output_hash"`
	OutputIdentity    string   `json:"output_identity_hash"`
	ImportedParent    bool     `json:"imported_parent"`
	ParentsResolved   bool     `json:"parents_resolved"`
	DifferentChild    bool     `json:"different_child"`
	Executed          bool     `json:"executed"`
	ExecutionStatuses []string `json:"execution_statuses"`
	GoalReached       bool     `json:"goal_reached"`
	CoverageBranches  uint64   `json:"coverage_branches"`
	CoverageDigest    string   `json:"coverage_digest_sha256"`
	StateDigest       string   `json:"state_digest_sha256,omitempty"`
	CompletedOffset   float64  `json:"completed_offset_seconds"`
}

type callIdentity struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Value    string `json:"value"`
	Calldata string `json:"calldata"`
}

func identityDigest(identities []callIdentity) (string, error) {
	encoded, err := json.Marshal(identities)
	if err != nil {
		return "", err
	}
	return sha256Hex(encoded), nil
}

func nativeSequenceIdentity(sequence calls.CallSequence) (string, error) {
	identities := make([]callIdentity, len(sequence))
	for index, element := range sequence {
		if element == nil || element.Call == nil || element.Call.To == nil || element.Call.Value == nil {
			return "", fmt.Errorf("sequence identity requires a concrete call at index %d", index)
		}
		identities[index] = callIdentity{
			From: element.Call.From.Hex(), To: element.Call.To.Hex(), Value: element.Call.Value.String(),
			Calldata: "0x" + hex.EncodeToString(element.Call.Data),
		}
	}
	return identityDigest(identities)
}

func stepSequenceIdentity(steps []stepRecord) (string, error) {
	identities := make([]callIdentity, len(steps))
	for index, step := range steps {
		identities[index] = callIdentity{From: step.From, To: step.To, Value: step.Value, Calldata: step.Calldata}
	}
	return identityDigest(identities)
}

func writeJSONLines(path string, records []lineageRecord) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(file)
	for _, record := range records {
		if err := encoder.Encode(record); err != nil {
			_ = file.Close()
			return err
		}
	}
	return file.Close()
}

func runObserved(fx *fixture, opts runOptions) error {
	runStarted := time.Now()
	if err := os.MkdirAll(filepath.Dir(opts.Output), 0755); err != nil {
		return err
	}
	if err := os.MkdirAll(opts.CorpusDir, 0755); err != nil {
		return err
	}
	nativeDir := strings.TrimSuffix(opts.Output, filepath.Ext(opts.Output)) + ".native"
	if !opts.Compact {
		if err := os.Mkdir(nativeDir, 0755); err != nil {
			return fmt.Errorf("native evidence directory must be new: %w", err)
		}
	}
	imports := []importedSequence{}
	paths, err := filepath.Glob(filepath.Join(opts.CorpusDir, "call_sequences", "*.json"))
	if err != nil {
		return err
	}
	for _, path := range paths {
		seq, err := readSequence(path, fx)
		if err != nil {
			return fmt.Errorf("reject corpus %s: %w", path, err)
		}
		h, err := seq.Hash()
		if err != nil {
			return err
		}
		identity, err := nativeSequenceIdentity(seq)
		if err != nil {
			return err
		}
		imports = append(imports, importedSequence{Path: path, Hash: h.Hex(), Identity: identity, Length: len(seq)})
	}
	if other, _ := filepath.Glob(filepath.Join(opts.CorpusDir, "test_results", "*.json")); len(other) != 0 {
		return fmt.Errorf("Stage 1 adapter does not accept test_results corpus")
	}
	if len(imports) > 0 && !opts.Campaign && !opts.External && opts.Tests != len(imports) {
		return fmt.Errorf("restart runs require --tests equal to imported sequence count (%d)", len(imports))
	}
	if opts.Campaign && opts.Tests <= len(imports) {
		return fmt.Errorf("campaign requires --tests greater than imported sequence count (%d)", len(imports))
	}
	platform := "crytic-compile"
	if opts.External {
		if !fx.External {
			return fmt.Errorf("external fuzzing requires an external scenario")
		}
		platform = "solc"
	}
	projectConfig, err := config.GetDefaultProjectConfig(platform)
	if err != nil {
		return err
	}
	var prebuilt *platforms.PrebuiltCompilationConfig
	if opts.External {
		artifact, err := externalFuzzerCompilation(fx)
		if err != nil {
			return err
		}
		prebuilt = platforms.NewPrebuiltCompilationConfig(fx.SourcePath, []compilationTypes.Compilation{artifact})
		if err := projectConfig.Compilation.SetPlatformConfig(prebuilt); err != nil {
			return err
		}
		projectConfig.Fuzzing.TransactionGasLimit = 4_000_000
	}
	projectConfig.Fuzzing.Workers = 1
	projectConfig.Fuzzing.WorkerResetLimit = opts.Tests + 1
	projectConfig.Fuzzing.TestLimit = 0
	projectConfig.Fuzzing.Timeout = 0
	projectConfig.Fuzzing.CallSequenceLength = opts.MaxSteps
	projectConfig.Fuzzing.PruneFrequency = 0
	projectConfig.Fuzzing.CorpusDirectory = opts.CorpusDir
	projectConfig.Fuzzing.CoverageFormats = []string{}
	projectConfig.Fuzzing.TargetContracts = []string{fx.Contract}
	if fx.HelperContract != "" {
		projectConfig.Fuzzing.TargetContracts = append(projectConfig.Fuzzing.TargetContracts, fx.HelperContract)
	}
	projectConfig.Fuzzing.SenderAddresses = []string{actor.Hex()}
	if walletTwoSenderScenario(fx) {
		projectConfig.Fuzzing.SenderAddresses = []string{actor.Hex(), common.HexToAddress("0x50000").Hex()}
	}
	projectConfig.Fuzzing.DeployerAddress = deployer.Hex()
	if len(fx.ConstructorArgs) > 0 {
		projectConfig.Fuzzing.ConstructorArgs = map[string]map[string]any{fx.Contract: fx.ConstructorArgs}
	}
	if fx.HelperContract != "" {
		if projectConfig.Fuzzing.ConstructorArgs == nil {
			projectConfig.Fuzzing.ConstructorArgs = map[string]map[string]any{}
		}
		constructorKey := "_dao"
		if fx.ID == "sb_auction_refund_dos" {
			constructorKey = "_auction"
		}
		projectConfig.Fuzzing.ConstructorArgs[fx.HelperContract] = map[string]any{constructorKey: "DeployedContract:" + fx.Contract}
	}
	// A built-in target receives its pinned balance as deployment value. A
	// file-loaded target may have a non-payable constructor, so its declared
	// third-party funds reach it through a forced send on the base chain.
	if fx.ConstructorWei != nil && fx.ConstructorWei.Sign() > 0 && fx.Spec == nil {
		projectConfig.Fuzzing.TargetContractsBalances = []*config.ContractBalance{{Int: *new(big.Int).Set(fx.ConstructorWei)}}
	}
	projectConfig.Fuzzing.MaxBlockNumberDelay = 0
	projectConfig.Fuzzing.MaxBlockTimestampDelay = 0
	if fx.Spec != nil {
		projectConfig.Fuzzing.MaxBlockTimestampDelay = fx.Spec.MaxTimestampDelay
	}
	projectConfig.Fuzzing.TestChainConfig.SkipAccountChecks = false
	projectConfig.Fuzzing.Testing.TestViewMethods = false
	if fx.External {
		for signature := range fx.Allowed {
			if fx.Spec != nil && len(fx.Spec.WarmupPrefixOnly) > 0 && len(imports) == 0 && opts.MaxSteps == 1 && !containsString(fx.Spec.WarmupPrefixOnly, signature) {
				continue
			}
			if fx.ID == "sb_simple_dao_reentry" && signature != "donate(address)" {
				continue
			}
			if fx.ID == "bec_batchoverflow" && len(imports) == 0 && opts.MaxSteps == 1 && signature != "approve(address,uint256)" {
				continue
			}
			if fx.ID == "sb_wallet02_refund_nosub" && len(imports) == 0 && opts.MaxSteps == 2 && signature != "deposit()" {
				continue
			}
			if (fx.ID == "sb_timelock_overflow" || fx.ID == "sb_timelock_funded_overflow") && len(imports) == 0 && opts.MaxSteps == 1 && signature != "deposit()" {
				continue
			}
			projectConfig.Fuzzing.Testing.TargetFunctionSignatures = append(
				projectConfig.Fuzzing.Testing.TargetFunctionSignatures, fx.Contract+"."+signature)
		}
		if fx.ID == "sb_auction_refund_dos" {
			projectConfig.Fuzzing.Testing.TargetFunctionSignatures = append(projectConfig.Fuzzing.Testing.TargetFunctionSignatures, fx.HelperContract+".placeBid()")
		} else if fx.HelperContract != "" && (len(imports) > 0 || opts.MaxSteps > 1) {
			helperCalls := []string{fx.HelperContract + ".deposit()", fx.HelperContract + ".attack(uint256)"}
			if fx.Spec != nil && fx.Spec.Helper != nil {
				helperCalls = []string{fx.HelperContract + ".configure()", fx.HelperContract + ".deposit()"}
				if len(imports) > 0 {
					helperCalls = append(helperCalls, fx.HelperContract+".attack(uint256)")
				}
			}
			projectConfig.Fuzzing.Testing.TargetFunctionSignatures = append(projectConfig.Fuzzing.Testing.TargetFunctionSignatures, helperCalls...)
		}
		sort.Strings(projectConfig.Fuzzing.Testing.TargetFunctionSignatures)
	}
	projectConfig.Fuzzing.Testing.TestAllContracts = false
	projectConfig.Fuzzing.Testing.StopOnNoTests = false
	projectConfig.Fuzzing.Testing.AssertionTesting.Enabled = false
	projectConfig.Fuzzing.Testing.PropertyTesting.Enabled = false
	projectConfig.Fuzzing.Testing.OptimizationTesting.Enabled = false
	projectConfig.Slither.UseSlither = false
	projectConfig.Logging.NoColor = true
	projectConfig.Logging.Level = zerolog.WarnLevel
	var compileConfig *platforms.CryticCompilationConfig
	if !opts.External {
		compileConfig = platforms.NewCryticCompilationConfig(fx.Project)
		compileConfig.ExportDirectory = strings.TrimSuffix(opts.Output, filepath.Ext(opts.Output)) + ".crytic-export"
		compileConfig.Args = []string{"--compile-force-framework", "foundry"}
		if err := projectConfig.Compilation.SetPlatformConfig(compileConfig); err != nil {
			return err
		}
	}
	configPath := strings.TrimSuffix(opts.Output, filepath.Ext(opts.Output)) + ".medusa-config.json"
	if err := writeJSON(configPath, projectConfig); err != nil {
		return err
	}
	f, err := fuzzing.NewFuzzer(*projectConfig)
	if err != nil {
		return err
	}
	needsForcedFunds := fx.Spec != nil && fx.ConstructorWei != nil && fx.ConstructorWei.Sign() > 0
	if needsForcedFunds || fx.ERC20Contract != "" {
		setup := f.Hooks.ChainSetupFunc
		f.Hooks.ChainSetupFunc = func(fuzzer *fuzzing.Fuzzer, testChain *chain.TestChain) (*executiontracer.ExecutionTrace, error) {
			trace, err := setup(fuzzer, testChain)
			if err != nil {
				return trace, err
			}
			if fx.ERC20Contract != "" {
				if err := setupExternalERC20(fx, testChain); err != nil {
					return nil, err
				}
			}
			if needsForcedFunds {
				if err := forceSendFunds(fx, testChain); err != nil {
					return nil, err
				}
			}
			return trace, nil
		}
	}
	if opts.External && len(f.ContractDefinitions()) != 1+map[bool]int{false: 0, true: 1}[fx.HelperContract != ""]+map[bool]int{false: 0, true: 1}[fx.ERC20Contract != ""]+map[bool]int{false: 0, true: 1}[len(fx.ForceSendInit) > 0] {
		return fmt.Errorf("external prebuilt compilation registered %d contracts", len(f.ContractDefinitions()))
	}
	report := &runReport{SchemaVersion: 1, AdapterVersion: adapterVersion, MedusaVersion: medusaVersion, GoVersion: runtime.Version(), Fixture: fx.ID, Seed: opts.Seed, RNGStrategy: "single_worker_seeded_native_random_values_new_sequences_only_sorted_methods", ObserverEnabled: opts.Observe, WorkerCount: 1, MaxSteps: opts.MaxSteps, ImportedSequences: len(imports), CorpusDirectory: opts.CorpusDir, ConfigPath: configPath, Mode: "native_warmup", Status: "running", Sequences: []*sequenceRecord{}, Lineage: []lineageRecord{}}
	if len(imports) > 0 {
		report.Mode = "native_restart"
	}
	if opts.External {
		report.Mode = "external_fuzzer"
		if opts.ExternalMutations {
			report.RNGStrategy = "single_worker_seeded_native_values_with_clock_seeded_corpus_choosers"
			report.GeneratorConfig = map[string]any{"new_sequence_probability": 0.5,
				"corpus_mutation_enabled": true, "residual_randomness": "Medusa corpus choosers"}
			report.LineageEnabled = opts.RecordLineage
			if opts.RecordLineage {
				if opts.LineageOutput == "" {
					opts.LineageOutput = strings.TrimSuffix(opts.Output, filepath.Ext(opts.Output)) + ".lineage.jsonl"
				}
				report.LineagePath = opts.LineageOutput
			}
			if opts.Compact {
				report.SchemaVersion = 3
				report.SequenceSafetyLimit = opts.Tests
				report.CompletionPath = opts.CompletionOutput
				report.LineagePath = opts.EventOutput
			}
		}
		if len(imports) > 0 && opts.Tests == len(imports) {
			report.Mode = "external_native_replay"
		} else if len(imports) > 0 {
			report.Mode = "external_continuation"
		}
	}
	if opts.Campaign {
		report.SchemaVersion = 2
		report.Mode = "native_campaign"
		report.RNGStrategy = "single_worker_seeded_worker_rng_default_medusa_v1.5.1_generator_and_mutator_internal_choosers_uncontrolled"
		report.LineageEnabled = opts.RecordLineage
		if opts.Compact {
			report.SchemaVersion = 3
			report.SequenceSafetyLimit = opts.Tests
			report.CompletionPath = opts.CompletionOutput
		}
		if opts.RecordLineage && !opts.Compact && opts.LineageOutput == "" {
			opts.LineageOutput = strings.TrimSuffix(opts.Output, filepath.Ext(opts.Output)) + ".lineage.jsonl"
		}
		if opts.RecordLineage && !opts.Compact {
			report.LineagePath = opts.LineageOutput
		} else if opts.RecordLineage && opts.Compact {
			report.LineagePath = opts.EventOutput
		}
	}
	report.Deployment = map[string]any{"actor": actor.Hex(), "deployer": deployer.Hex(), "target": targetAddress.Hex(), "contract": fx.Contract, "constructor_arguments": fx.ConstructorArgs, "constructor_value_wei": "0"}
	if fx.ConstructorWei != nil {
		report.Deployment["constructor_value_wei"] = fx.ConstructorWei.String()
	}
	if fx.Spec != nil {
		report.Deployment["target_balance_wei"] = fx.ConstructorWei.String()
		report.Deployment["spec_observer"] = fx.Spec.Observer.Kind
		report.Deployment["spec_source_key"] = fx.Spec.SourceKey
	}
	if fx.ERC20Contract != "" {
		report.Deployment["erc20"] = fx.ERC20Address.Hex()
		report.Deployment["erc20_contract"] = fx.ERC20Contract
		report.Deployment["erc20_total_supply"] = fx.ERC20TotalSupply.String()
		report.Deployment["erc20_approved_target"] = targetAddress.Hex()
		report.Deployment["erc20_runtime_sha256"] = sha256Hex(fx.ERC20Runtime)
	}
	var found bool
	for _, def := range f.ContractDefinitions() {
		sort.Slice(def.AssertionTestMethods, func(i, j int) bool { return def.AssertionTestMethods[i].Sig < def.AssertionTestMethods[j].Sig })
		if fx.ERC20Contract != "" && def.Name() == fx.ERC20Contract {
			compiled := def.CompiledContract()
			if !bytes.Equal(compiled.InitBytecode, fx.ERC20Init) || !bytes.Equal(compiled.RuntimeBytecode, fx.ERC20Runtime) || !reflect.DeepEqual(compiled.Abi, fx.ERC20ABI) {
				return fmt.Errorf("actual generic ERC20 bytecode or ABI differs from pinned compilation")
			}
			continue
		}
		if fx.HelperContract != "" && def.Name() == fx.HelperContract {
			compiled := def.CompiledContract()
			if !bytes.Equal(compiled.InitBytecode, fx.HelperInit) || !bytes.Equal(compiled.RuntimeBytecode, fx.HelperRuntime) || !reflect.DeepEqual(compiled.Abi, fx.HelperABI) {
				return fmt.Errorf("actual SimpleDAO helper bytecode or ABI differs from pinned compilation")
			}
			continue
		}
		if def.Name() != fx.Contract {
			continue
		}
		found = true
		compiled := def.CompiledContract()
		if !bytes.Equal(compiled.InitBytecode, fx.Init) || !bytes.Equal(compiled.RuntimeBytecode, fx.Runtime) {
			return fmt.Errorf("actual Medusa bytecode differs from prebuilt Forge target")
		}
		if len(compiled.Abi.Methods) != len(fx.ABI.Methods) {
			return fmt.Errorf("actual Medusa ABI differs from Forge target")
		}
		if !reflect.DeepEqual(compiled.Abi, fx.ABI) {
			return fmt.Errorf("actual parsed Medusa ABI differs from parsed Forge ABI")
		}
		for name, method := range fx.ABI.Methods {
			other, ok := compiled.Abi.Methods[name]
			if !ok || other.Sig != method.Sig || other.StateMutability != method.StateMutability || fmt.Sprint(other.Outputs) != fmt.Sprint(method.Outputs) {
				return fmt.Errorf("actual Medusa ABI method differs: %s", name)
			}
		}
		sourceSHA, err := fileSHA(fx.SourcePath)
		if err != nil {
			return err
		}
		artifactSHA := ""
		if !opts.External {
			artifactSHA, err = fileSHA(fx.ArtifactPath)
			if err != nil {
				return err
			}
		}
		foundrySHA := ""
		if !opts.External {
			foundrySHA, err = fileSHA(filepath.Join(fx.Project, "foundry.toml"))
			if err != nil {
				return err
			}
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, fx.ArtifactABI); err != nil {
			return err
		}
		build := map[string]any{"hash_algorithm": "sha256", "source_path": fx.SourcePath, "source_sha256": sourceSHA, "artifact_path": fx.ArtifactPath, "artifact_sha256": artifactSHA, "foundry_config_sha256": foundrySHA, "abi_sha256": sha256Hex(compact.Bytes()), "init_bytecode_sha256": sha256Hex(compiled.InitBytecode), "runtime_bytecode_sha256": sha256Hex(compiled.RuntimeBytecode), "medusa_build_matches_forge": !opts.External, "compiler": "forge-crytic"}
		if opts.External {
			if fx.Spec != nil {
				build["compiler"] = fx.Build.Compiler
				build["solc_binary_sha256"] = fx.Build.SolcBinary
				build["source_key"] = fx.Build.SourceKey
				build["arch_x86_64_wrapped"] = fx.Build.ArchWrapped
				build["force_send_init_sha256"] = fx.Build.ForceSendInitSHA256
				build["target_funding"] = "none"
				if len(fx.ForceSendInit) > 0 {
					build["target_funding"] = "forced_send"
				}
			} else {
				build["compiler"] = externalTargets[fx.ID].compilerLabel() + " standard-json"
			}
			build["optimizer"] = false
			build["evm_version"] = externalEVMVersion(fx)
			build["medusa_build_matches_pinned_bytecode"] = true
			build["transaction_gas_limit"] = projectConfig.Fuzzing.TransactionGasLimit
		} else {
			build["crytic_export_directory"] = compileConfig.ExportDirectory
		}
		if fx.ERC20Contract != "" {
			tokenSourceSHA, err := fileSHA(fx.ERC20SourcePath)
			if err != nil {
				return err
			}
			var tokenABI bytes.Buffer
			if err := json.Compact(&tokenABI, fx.ERC20ABIJSON); err != nil {
				return err
			}
			build["erc20_source_path"] = fx.ERC20SourcePath
			build["erc20_source_sha256"] = tokenSourceSHA
			build["erc20_abi_sha256"] = sha256Hex(tokenABI.Bytes())
			build["erc20_init_bytecode_sha256"] = sha256Hex(fx.ERC20Init)
			build["erc20_runtime_bytecode_sha256"] = sha256Hex(fx.ERC20Runtime)
		}
		report.Build = build
	}
	if !found {
		return fmt.Errorf("Medusa compilation missing fixture contract")
	}
	defaultGenerator := f.Hooks.NewCallSequenceGeneratorConfigFunc
	f.Hooks.NewCallSequenceGeneratorConfigFunc = func(fuzzer *fuzzing.Fuzzer, values *valuegeneration.ValueSet, rng *rand.Rand) (*fuzzing.CallSequenceGeneratorConfig, error) {
		rng.Seed(opts.Seed)
		cfg, err := defaultGenerator(fuzzer, values, rng)
		if err != nil {
			return nil, err
		}
		if opts.Campaign {
			report.GeneratorConfig = map[string]any{
				"new_sequence_probability":                      cfg.NewSequenceProbability,
				"random_unmodified_corpus_head_weight":          cfg.RandomUnmodifiedCorpusHeadWeight,
				"random_unmodified_corpus_tail_weight":          cfg.RandomUnmodifiedCorpusTailWeight,
				"random_unmodified_splice_at_random_weight":     cfg.RandomUnmodifiedSpliceAtRandomWeight,
				"random_unmodified_interleave_at_random_weight": cfg.RandomUnmodifiedInterleaveAtRandomWeight,
				"random_mutated_corpus_head_weight":             cfg.RandomMutatedCorpusHeadWeight,
				"random_mutated_corpus_tail_weight":             cfg.RandomMutatedCorpusTailWeight,
				"random_mutated_splice_at_random_weight":        cfg.RandomMutatedSpliceAtRandomWeight,
				"random_mutated_interleave_at_random_weight":    cfg.RandomMutatedInterleaveAtRandomWeight,
				"value_generator_type":                          fmt.Sprintf("%T", cfg.ValueGenerator),
				"value_mutator_type":                            fmt.Sprintf("%T", cfg.ValueMutator),
				"recording_patch":                               "medusa-v1.5.1-lineage.patch",
				"recording_rng_calls":                           0,
				"lineage_output_enabled":                        opts.RecordLineage,
			}
			return cfg, nil
		}
		// Medusa's corpus choosers own independent clock-seeded RNGs. Stage 1
		// never invokes them; this is an integration mode, not a stock baseline.
		cfg.NewSequenceProbability = 1
		if opts.External && opts.ExternalMutations {
			cfg.NewSequenceProbability = 0.5
		}
		nativeRandom := valuegeneration.NewRandomValueGenerator(&valuegeneration.RandomValueGeneratorConfig{}, rng)
		cfg.ValueGenerator, cfg.ValueMutator = nativeRandom, nativeRandom
		return cfg, nil
	}
	var eventWriter *compactEventWriter
	if opts.Compact {
		eventWriter, err = newCompactEventWriter(opts.EventOutput)
		if err != nil {
			return err
		}
	}
	var timedOut atomic.Bool
	var limitReached atomic.Bool
	var current []stepRecord
	var currentRecords []*sequenceRecord
	var currentSequence calls.CallSequence
	knownIdentities := make(map[string]string, len(imports)+opts.Tests)
	importedHashes := make(map[string]bool, len(imports))
	for _, imported := range imports {
		knownIdentities[imported.Hash] = imported.Identity
		importedHashes[imported.Hash] = true
	}
	cumulativeCoverage := coverage.NewCoverageMaps()
	markers := coverageMarkers(fx.Runtime)
	var sequenceIndex int
	var fuzzStarted time.Time
	var startupElapsed float64
	var lastObservedOffset float64
	f.Events.WorkerCreated.Subscribe(func(event fuzzing.FuzzerWorkerCreatedEvent) error {
		event.Worker.Events.FuzzerWorkerChainSetup.Subscribe(func(setup fuzzing.FuzzerWorkerChainSetupEvent) error {
			if def := setup.Worker.DeployedContract(targetAddress); def == nil || def.Name() != fx.Contract {
				return fmt.Errorf("actual deployment does not match fixed address")
			}
			if !bytes.Equal(setup.Chain.State().GetCode(targetAddress), fx.Runtime) {
				return fmt.Errorf("actual deployed runtime differs from artifact")
			}
			if fx.HelperContract != "" {
				helperAddress := crypto.CreateAddress(deployer, 1)
				if def := setup.Worker.DeployedContract(helperAddress); def == nil || def.Name() != fx.HelperContract || !bytes.Equal(setup.Chain.State().GetCode(helperAddress), fx.HelperRuntime) {
					return fmt.Errorf("actual SimpleDAO helper deployment differs from pinned runtime")
				}
				report.Deployment["helper"] = helperAddress.Hex()
			}
			if fx.ERC20Contract != "" {
				if !bytes.Equal(setup.Chain.State().GetCode(fx.ERC20Address), fx.ERC20Runtime) {
					return fmt.Errorf("actual generic ERC20 deployment differs from pinned runtime")
				}
				total, err := readERC20Number(fx, setup.Chain, "totalSupply")
				if err != nil || total.Cmp(fx.ERC20TotalSupply) != 0 {
					return fmt.Errorf("actual generic ERC20 total supply differs from frozen setup: %v", err)
				}
				deployerBalance, err := readERC20Number(fx, setup.Chain, "balanceOf", deployer)
				if err != nil || deployerBalance.Cmp(fx.ERC20TotalSupply) != 0 {
					return fmt.Errorf("actual generic ERC20 deployer balance differs from frozen setup: %v", err)
				}
				for _, account := range []common.Address{actor, other, targetAddress} {
					balance, readErr := readERC20Number(fx, setup.Chain, "balanceOf", account)
					if readErr != nil || balance.Sign() != 0 {
						return fmt.Errorf("actual generic ERC20 non-deployer balance is not zero: %v", readErr)
					}
				}
				allowance, err := readERC20Number(fx, setup.Chain, "allowance", deployer, targetAddress)
				if err != nil || allowance.Cmp(fx.ERC20TotalSupply) != 0 {
					return fmt.Errorf("actual generic ERC20 allowance differs from frozen setup: %v", err)
				}
			}
			if fx.ConstructorWei != nil && setup.Chain.State().GetBalance(targetAddress).ToBig().Cmp(fx.ConstructorWei) != 0 {
				return fmt.Errorf("actual deployment balance differs from pinned constructor value")
			}
			if len(fx.CallbackRuntime) > 0 && fx.HelperContract == "" {
				value, _, err := readView(setup.Chain, fx, "callback")
				if err != nil || len(value) != 1 {
					return fmt.Errorf("callback address read failed: %v", err)
				}
				callbackAddress, ok := value[0].(common.Address)
				if !ok || !bytes.Equal(setup.Chain.State().GetCode(callbackAddress), fx.CallbackRuntime) {
					return fmt.Errorf("actual callback runtime differs from artifact")
				}
				report.Deployment["callback"] = callbackAddress.Hex()
			}
			// Native corpus processing removes per-transaction coverage before
			// the test hook. Copy only its counts at the earlier capture event.
			hooks, meter := &tracing.Hooks{}, (*senderPayoutMeter)(nil)
			if fx.Spec != nil && fx.Spec.Observer.Kind == "payout_not_above_deposit" {
				meter = newSenderPayoutMeter(fx.Spec.Senders)
				hooks = meter.hooks()
			}
			setup.Chain.AddTracer(&chain.TestChainTracer{
				Tracer: &tracers.Tracer{Hooks: hooks},
				CaptureTxEndSetAdditionalResults: func(result *chainTypes.MessageResults) {
					if meter != nil {
						result.AdditionalResults[senderPayoutKey] = meter.reading()
					}
					if cm := coverage.GetCoverageTracerResults(result); cm != nil {
						result.AdditionalResults["seedbridge.coverage_branches"] = cm.BranchesHit()
						if _, err := cumulativeCoverage.Update(cm); err != nil {
							result.AdditionalResults["seedbridge.coverage_error"] = err.Error()
							return
						}
						result.AdditionalResults["seedbridge.cumulative_coverage_branches"] = cumulativeCoverage.BranchesHit()
						markerSet, markerHits, digest, err := fixtureCoverageSnapshot(cm, fx, markers)
						if err != nil {
							result.AdditionalResults["seedbridge.coverage_error"] = err.Error()
							return
						}
						result.AdditionalResults["seedbridge.coverage_digest"] = digest
						result.AdditionalResults["seedbridge.coverage_markers"] = markerSet
						result.AdditionalResults["seedbridge.coverage_marker_hits"] = markerHits
						markerSet, markerHits, digest, err = fixtureCoverageSnapshot(cumulativeCoverage, fx, markers)
						if err != nil {
							result.AdditionalResults["seedbridge.coverage_error"] = err.Error()
							return
						}
						result.AdditionalResults["seedbridge.cumulative_coverage_digest"] = digest
						result.AdditionalResults["seedbridge.cumulative_coverage_markers"] = markerSet
						result.AdditionalResults["seedbridge.cumulative_coverage_marker_hits"] = markerHits
					}
				},
			}, true, false)
			return nil
		})
		event.Worker.Events.CallSequenceTesting.Subscribe(func(_ fuzzing.FuzzerWorkerCallSequenceTestingEvent) error {
			current, currentRecords, currentSequence = nil, nil, nil
			sequenceIndex++
			return nil
		})
		event.Worker.Events.CallSequenceTested.Subscribe(func(event fuzzing.FuzzerWorkerCallSequenceTestedEvent) error {
			report.CompletedSequences++
			if len(currentRecords) == 0 {
				return fmt.Errorf("native sequence completed without executed calls")
			}
			last := currentRecords[len(currentRecords)-1]
			last.Complete = true
			lastObservedOffset = time.Since(runStarted).Seconds()
			var completedLineage *lineageRecord
			if (opts.Campaign || opts.ExternalMutations) && opts.RecordLineage {
				// Medusa may admit an intermediate prefix when it adds coverage.
				// Retain every executed prefix identity so a later native parent
				// selection can be resolved without guessing from a full sequence.
				for _, executed := range currentRecords {
					prefixIdentity, err := stepSequenceIdentity(executed.Steps)
					if err != nil {
						return err
					}
					knownIdentities[executed.MedusaHash] = prefixIdentity
				}
				generation := event.Worker.CallSequenceGeneration()
				identity, err := stepSequenceIdentity(last.Steps)
				if err != nil {
					return err
				}
				lineage := &lineageRecord{
					GenerationID: generation.GenerationID, SequenceIndex: sequenceIndex,
					Kind: generation.Kind, Strategy: generation.Strategy,
					ParentHashes: append([]string(nil), generation.ParentHashes...),
					OutputHash:   last.MedusaHash, OutputIdentity: identity, Executed: true,
					ParentsResolved:  len(generation.ParentHashes) > 0,
					CoverageBranches: last.Steps[len(last.Steps)-1].CumulativeCoverageBranches,
					CoverageDigest:   last.Steps[len(last.Steps)-1].CumulativeCoverageDigest,
					StateDigest:      last.Steps[len(last.Steps)-1].StateDigest,
					CompletedOffset:  time.Since(fuzzStarted).Seconds(),
				}
				lineage.ExecutionStatuses = make([]string, len(last.Steps))
				lineage.DifferentChild = generation.Kind == "mutation" && len(generation.ParentHashes) > 0
				for index, step := range last.Steps {
					lineage.ExecutionStatuses[index] = step.Status
					if step.Goal != nil && *step.Goal {
						lineage.GoalReached = true
					}
				}
				for _, parentHash := range generation.ParentHashes {
					parentIdentity, ok := knownIdentities[parentHash]
					if !ok {
						lineage.ParentsResolved = false
						lineage.DifferentChild = false
						continue
					}
					lineage.ParentIdentities = append(lineage.ParentIdentities, parentIdentity)
					if parentIdentity == identity {
						lineage.DifferentChild = false
					}
					if importedHashes[parentHash] {
						lineage.ImportedParent = true
					}
				}
				knownIdentities[last.MedusaHash] = identity
				completedLineage = lineage
				if !opts.Compact {
					report.Lineage = append(report.Lineage, *lineage)
				}
				switch generation.Kind {
				case "startup_replay":
					report.StartupReplays++
					if lineage.CompletedOffset > startupElapsed {
						startupElapsed = lineage.CompletedOffset
					}
				case "mutation":
					report.MutationSequences++
				case "new_sequence":
					report.NewSequences++
				default:
					return fmt.Errorf("recording patch returned unknown generation kind %q", generation.Kind)
				}
			}
			if sequenceIndex <= len(imports) {
				var matched *importedSequence
				for i := range imports {
					if imports[i].Hash == last.MedusaHash && imports[i].Length == len(last.Steps) {
						matched = &imports[i]
						break
					}
				}
				if matched == nil {
					return fmt.Errorf("native startup sequence differs from imported input")
				}
				last.SourceNativePath = matched.Path
				last.Replayed = true
				if !timedOut.Load() {
					// At v1.5.1 this completion event is downstream of the native
					// admission call. All test providers are disabled, our hook returns
					// no shrink requests, and no cancellation occurred before this point.
					last.Admitted = true
					last.AdmissionStatus = "admitted_for_mutation"
					last.AdmissionEvidence = map[string]any{"kind": "medusa_v1.5.1_post_sequence_event", "event": "FuzzerWorker.CallSequenceTested", "native_input_hash_matched": true, "full_sequence_executed": true, "shrink_requests": 0, "cancellation_before_event": false, "source": "https://github.com/crytic/medusa/blob/v1.5.1/fuzzing/fuzzer_worker.go", "limitation": "source-bound control-flow evidence; no private chooser introspection"}
				}
			}
			if opts.Compact {
				payload, digest, encodeErr := marshalSequence(currentSequence)
				if encodeErr != nil {
					return encodeErr
				}
				refs, refsErr := compactPrefixReferences(currentRecords)
				if refsErr != nil {
					return refsErr
				}
				last.NativeDigest = digest
				last.NativePath = fmt.Sprintf("compact-events://sequence/%d", sequenceIndex)
				if writeErr := eventWriter.writeSequence(last, completedLineage, refs, payload); writeErr != nil {
					return writeErr
				}
			}
			if report.CompletedSequences >= opts.Tests {
				limitReached.Store(true)
				f.Stop()
			}
			return nil
		})
		return nil
	})
	f.Hooks.CallSequenceTestFuncs = append(f.Hooks.CallSequenceTestFuncs, func(worker *fuzzing.FuzzerWorker, seq calls.CallSequence) ([]fuzzing.ShrinkCallSequenceRequest, error) {
		element := seq[len(seq)-1]
		var previous []any
		if len(current) > 0 {
			previous = current[len(current)-1].Observe
		}
		var ledger map[string]string
		if len(current) > 0 {
			ledger = current[len(current)-1].Ledger
		}
		step, err := observeStep(fx, worker.Chain(), element, len(seq)-1, opts.Observe, cumulativeCoverage, previous, ledger)
		if err != nil {
			return nil, err
		}
		current = append(current, step)
		path, digest := fmt.Sprintf("compact-events://pending/%d", sequenceIndex), ""
		if opts.Compact {
			currentSequence, err = seq.Clone()
			if err != nil {
				return nil, err
			}
		} else {
			path = filepath.Join(nativeDir, fmt.Sprintf("sequence-%05d-prefix-%d.json", sequenceIndex, len(seq)))
			digest, err = writeSequence(path, seq)
			if err != nil {
				return nil, err
			}
		}
		hash, err := seq.Hash()
		if err != nil {
			return nil, err
		}
		origin := "native_generated_prefix"
		if sequenceIndex <= len(imports) {
			origin = "native_imported_prefix"
		}
		record := &sequenceRecord{SequenceIndex: sequenceIndex, Origin: origin, NativePath: path, NativeDigest: digest, MedusaHash: hash.Hex(), Steps: append([]stepRecord(nil), current...), AdmissionStatus: "not_checked"}
		currentRecords = append(currentRecords, record)
		if !opts.Compact {
			report.Sequences = append(report.Sequences, record)
		}
		return nil, nil
	})
	started := time.Now()
	fuzzStarted = started
	searchStartedOffset := time.Since(runStarted).Seconds()
	timer := time.AfterFunc(opts.Timeout, func() { timedOut.Store(true); f.Stop() })
	err = f.Start()
	timer.Stop()
	searchStoppedOffset := time.Since(runStarted).Seconds()
	report.ElapsedSeconds = time.Since(started).Seconds()
	if opts.FlushDelay > 0 {
		time.Sleep(opts.FlushDelay)
	}
	if opts.Compact {
		if len(currentRecords) > 0 && !currentRecords[len(currentRecords)-1].Complete {
			partial := currentRecords[len(currentRecords)-1]
			payload, digest, encodeErr := marshalSequence(currentSequence)
			var refs []compactPrefixReference
			if encodeErr == nil {
				refs, encodeErr = compactPrefixReferences(currentRecords)
			}
			if encodeErr == nil {
				partial.NativeDigest = digest
				partial.NativePath = fmt.Sprintf("compact-events://partial/%d", sequenceIndex)
				encodeErr = eventWriter.writePartial(partial, refs, payload)
			}
			if encodeErr != nil && err == nil {
				err = encodeErr
			}
		}
		metadata, closeErr := eventWriter.close()
		if closeErr != nil && err == nil {
			err = closeErr
		} else if closeErr == nil {
			report.CompactEvents = metadata
		}
	}
	evidencePayloadFinishedOffset := time.Since(runStarted).Seconds()
	if opts.Campaign {
		totalElapsed := time.Since(runStarted).Seconds()
		report.NativeTiming = map[string]float64{
			"setup_before_fuzz": searchStartedOffset,
			"startup_replay":    startupElapsed,
			"continuation":      max(0, report.ElapsedSeconds-startupElapsed),
			"fuzz_total":        report.ElapsedSeconds,
			"adapter_total":     totalElapsed,
		}
		report.OnlineTiming = map[string]float64{
			"search_started":            searchStartedOffset,
			"search_stopped":            searchStoppedOffset,
			"last_observed_event":       lastObservedOffset,
			"evidence_payload_finished": evidencePayloadFinishedOffset,
		}
	}
	report.CoverageBranches = cumulativeCoverage.BranchesHit()
	report.CoverageMarkers, report.CoverageMarkerHits, report.CoverageDigest, _ = fixtureCoverageSnapshot(cumulativeCoverage, fx, markers)
	report.TimedOut = timedOut.Load()
	report.Status, report.Error = classifyRunOutcome(err, report.TimedOut)
	if err != nil {
		report.StopReason = "tool_error"
	} else if report.TimedOut {
		report.StopReason = "time_limit"
	} else if limitReached.Load() {
		report.StopReason = "sequence_limit"
	} else {
		report.StopReason = "cancelled"
	}
	if (opts.Campaign || opts.ExternalMutations) && opts.RecordLineage && !opts.Compact {
		if writeErr := writeJSONLines(opts.LineageOutput, report.Lineage); writeErr != nil {
			return writeErr
		}
	}
	if writeErr := writeJSON(opts.Output, report); writeErr != nil {
		return writeErr
	}
	if opts.Compact {
		reportFinishedOffset := time.Since(runStarted).Seconds()
		if writeErr := writeJSON(opts.CompletionOutput, map[string]any{
			"schema_version":          1,
			"status":                  report.Status,
			"stop_reason":             report.StopReason,
			"search_started":          searchStartedOffset,
			"search_stopped":          searchStoppedOffset,
			"last_observed_event":     lastObservedOffset,
			"event_stream_finished":   evidencePayloadFinishedOffset,
			"evidence_flush_finished": reportFinishedOffset,
		}); writeErr != nil {
			return writeErr
		}
	}
	if err != nil {
		return err
	}
	if report.TimedOut {
		return fmt.Errorf("fuzzing timeout; partial evidence saved to %s", opts.Output)
	}
	if report.CompletedSequences != opts.Tests {
		return fmt.Errorf("completed sequence count differs from requested count")
	}
	return nil
}

func classifyRunOutcome(runErr error, timedOut bool) (string, string) {
	if runErr != nil {
		return "tool_error", runErr.Error()
	}
	if timedOut {
		return "timeout", ""
	}
	return "complete", ""
}

func observeStep(fx *fixture, testChain *chain.TestChain, element *calls.CallSequenceElement, index int, enabled bool, cumulative *coverage.CoverageMaps, previous []any, ledger map[string]string) (stepRecord, error) {
	msg := element.Call
	selectedABI := fx.ABI
	if fx.HelperContract != "" && msg.To != nil && *msg.To == crypto.CreateAddress(deployer, 1) {
		selectedABI = fx.HelperABI
	}
	method, err := selectedABI.MethodById(msg.Data)
	signature := ""
	arguments := []string{}
	if err != nil {
		if !fx.External {
			return stepRecord{}, fmt.Errorf("native generator calldata is not in fixture ABI: %w", err)
		}
		signature = fmt.Sprintf("unknown(0x%x)", msg.Data[:min(4, len(msg.Data))])
	} else {
		if !fx.Allowed[method.Sig] && !fx.External {
			return stepRecord{}, fmt.Errorf("native generator called unsupported fixture method %s", method.Sig)
		}
		signature = method.Sig
		decoded, decodeErr := method.Inputs.Unpack(msg.Data[4:])
		if decodeErr != nil {
			if !fx.External {
				return stepRecord{}, decodeErr
			}
			signature = "malformed(" + method.Sig + ")"
		} else {
			for _, value := range decoded {
				arguments = append(arguments, fmt.Sprint(value))
			}
		}
	}
	result := element.ChainReference.MessageResults()
	step := stepRecord{Index: index, From: msg.From.Hex(), To: msg.To.Hex(), Nonce: msg.Nonce, Value: msg.Value.String(), Calldata: "0x" + hex.EncodeToString(msg.Data), Signature: signature, Arguments: arguments, Status: "success", Success: !result.ExecutionResult.Failed(), BlockNumber: element.ChainReference.BlockNumber, BlockTimestamp: element.ChainReference.BlockTimestamp, GasUsed: result.Receipt.GasUsed, ReturnData: "0x" + hex.EncodeToString(result.ExecutionResult.ReturnData)}
	if !step.Success {
		step.Status = "revert"
	}
	step.CoverageBranches, _ = result.AdditionalResults["seedbridge.coverage_branches"].(uint64)
	step.CumulativeCoverageBranches = cumulative.BranchesHit()
	if message, ok := result.AdditionalResults["seedbridge.coverage_error"].(string); ok {
		return step, fmt.Errorf("coverage observer: %s", message)
	}
	step.CoverageDigest, _ = result.AdditionalResults["seedbridge.coverage_digest"].(string)
	step.CumulativeCoverageDigest, _ = result.AdditionalResults["seedbridge.cumulative_coverage_digest"].(string)
	step.CoverageMarkers, _ = result.AdditionalResults["seedbridge.coverage_markers"].([]string)
	step.CumulativeCoverageMarkers, _ = result.AdditionalResults["seedbridge.cumulative_coverage_markers"].([]string)
	step.CoverageMarkerHits, _ = result.AdditionalResults["seedbridge.coverage_marker_hits"].(map[string]uint64)
	step.CumulativeCoverageHits, _ = result.AdditionalResults["seedbridge.cumulative_coverage_marker_hits"].(map[string]uint64)
	if step.CoverageDigest == "" {
		return step, fmt.Errorf("native transaction coverage was unavailable")
	}
	step.SenderPayoutWei, _ = result.AdditionalResults[senderPayoutKey].(string)
	step.StateRootBeforeObserver = testChain.State().IntermediateRoot(false).Hex()
	if enabled && fx.External {
		if err := observeExternal(fx, testChain, &step, previous, ledger); err != nil {
			return step, err
		}
		return step, nil
	}
	if enabled {
		observation, raw, err := readView(testChain, fx, "observe")
		if err != nil {
			return step, err
		}
		if len(observation) != 4 {
			return step, fmt.Errorf("observe must return four values")
		}
		goal, ok := observation[3].(bool)
		if !ok {
			return step, fmt.Errorf("observe goal must be bool")
		}
		step.Observe = []any{fmt.Sprint(observation[0]), fmt.Sprint(observation[1]), fmt.Sprint(observation[2]), goal}
		step.Goal, step.StateDigest = &goal, sha256Hex(raw)
		invariant, _, err := readView(testChain, fx, "invariantHolds")
		if err != nil {
			return step, err
		}
		if len(invariant) != 1 {
			return step, fmt.Errorf("invariantHolds must return one bool")
		}
		holds, ok := invariant[0].(bool)
		if !ok {
			return step, fmt.Errorf("invariantHolds must return bool")
		}
		step.InvariantHolds = &holds
		if fx.Safety && !fx.External {
			property, _, err := readView(testChain, fx, "propertyHolds")
			if err != nil {
				return step, err
			}
			if len(property) != 1 {
				return step, fmt.Errorf("propertyHolds must return one bool")
			}
			propertyHolds, ok := property[0].(bool)
			if !ok {
				return step, fmt.Errorf("propertyHolds must return bool")
			}
			computedHolds, err := independentSafetyProperty(fx.PropertyID, observation)
			if err != nil {
				return step, err
			}
			if propertyHolds != computedHolds || goal == computedHolds {
				return step, fmt.Errorf("safety observer disagrees with independently computed property")
			}
			step.PropertyHolds = &propertyHolds
		}
		if len(fx.CallbackRuntime) > 0 {
			depth, _, err := readView(testChain, fx, "maxDepth")
			if err != nil || len(depth) != 1 {
				return step, fmt.Errorf("reentry depth observer failed: %v", err)
			}
			callbacks, _, err := readView(testChain, fx, "callbackCount")
			if err != nil || len(callbacks) != 1 {
				return step, fmt.Errorf("reentry callback observer failed: %v", err)
			}
			step.ReentryMaxDepth = fmt.Sprint(depth[0])
			step.ReentryCallbackCount = fmt.Sprint(callbacks[0])
		}
	}
	step.StateRootAfterObserver = testChain.State().IntermediateRoot(false).Hex()
	step.ObserverStateUnchanged = step.StateRootBeforeObserver == step.StateRootAfterObserver
	if !step.ObserverStateUnchanged {
		return step, fmt.Errorf("observer changed persistent state")
	}
	return step, nil
}

func independentSafetyProperty(propertyID string, observation []any) (bool, error) {
	if len(observation) != 4 {
		return false, fmt.Errorf("safety observation requires four values")
	}
	values := make([]*big.Int, 3)
	for i := 0; i < 3; i++ {
		value, ok := new(big.Int).SetString(fmt.Sprint(observation[i]), 10)
		maximum := big.NewInt(100)
		if propertyID == "reentry_conservation" && i == 1 {
			maximum = big.NewInt(200)
		}
		if !ok || value.Sign() < 0 || value.Cmp(maximum) > 0 {
			return false, fmt.Errorf("safety observation field %d exceeds its bound", i)
		}
		values[i] = value
	}
	switch propertyID {
	case "allocation_conservation", "reentry_conservation":
		return values[0].Cmp(new(big.Int).Add(values[1], values[2])) == 0, nil
	case "reservation_conservation":
		sum := new(big.Int).Add(values[0], values[1])
		sum.Add(sum, values[2])
		return sum.Cmp(big.NewInt(100)) == 0, nil
	case "approval_bound":
		if values[0].Cmp(big.NewInt(3)) > 0 {
			return false, fmt.Errorf("request phase exceeds declared bound")
		}
		return values[2].Cmp(values[1]) <= 0, nil
	default:
		return false, fmt.Errorf("unsupported independent safety property %q", propertyID)
	}
}

func readView(testChain *chain.TestChain, fx *fixture, name string) ([]any, []byte, error) {
	return readViewArgs(testChain, fx, name)
}

func readViewArgs(testChain *chain.TestChain, fx *fixture, name string, args ...any) ([]any, []byte, error) {
	data, err := fx.ABI.Pack(name, args...)
	if err != nil {
		return nil, nil, err
	}
	msg := calls.NewCallMessage(actor, &targetAddress, 0, big.NewInt(0), 1000000, big.NewInt(0), big.NewInt(0), big.NewInt(0), data)
	msg.SkipNonceChecks = true
	result, err := testChain.CallContract(msg.ToCoreMessage(), nil)
	if err != nil {
		return nil, nil, err
	}
	if result == nil || result.Failed() {
		return nil, nil, fmt.Errorf("fixture getter %s failed", name)
	}
	values, err := fx.ABI.Unpack(name, result.ReturnData)
	return values, result.ReturnData, err
}
