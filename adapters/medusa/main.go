package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const adapterVersion = "0.2.0"
const medusaVersion = "v1.5.1"

func main() {
	if err := runCLI(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "medusa-adapter:", err)
		os.Exit(1)
	}
}

func runCLI(args []string) error {
	if len(args) == 0 {
		return errors.New("expected version, v2-bounds, run-observed, run-campaign, decode-corpus, roundtrip, encode-candidate, encode-suffix, encode-batch, replay-external, or fuzz-external")
	}
	if args[0] == "version" {
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"adapter_version": adapterVersion, "medusa_version": medusaVersion})
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fixtureID := fs.String("fixture", "", "one of the four repository teaching fixtures")
	specPath := fs.String("spec", "", "JSON target specification for a file-loaded external target")
	projectDir := fs.String("project-dir", "", "optional isolated copy of the selected built-in fixture")
	input := fs.String("input", "", "native sequence file")
	output := fs.String("output", "", "new output JSON file")
	argument := fs.String("argument", "", "decimal uint256 suffix argument")
	abiType := fs.String("abi-type", "", "bounded v2 dynamic ABI type")
	planPath := fs.String("plan", "", "JSON plan containing one or two concrete suffix calls")
	prefixLength := fs.Int("prefix-length", 0, "optional positive prefix length for codec commands")
	corpusDir := fs.String("corpus-dir", "", "local corpus directory")
	lineageOutput := fs.String("lineage-output", "", "new JSONL lineage output for run-campaign")
	eventOutput := fs.String("event-output", "", "new gzip JSONL compact event output")
	completionOutput := fs.String("completion-output", "", "new compact timing completion marker")
	seed := fs.Int64("seed", 1, "single worker RNG seed")
	tests := fs.Int("tests", 100, "number of complete sequences; stop only at the completion event")
	maxSteps := fs.Int("max-steps", 3, "new sequence length, 1 to 5")
	timeout := fs.Duration("timeout", 30*time.Second, "fuzzing wall-clock limit after compilation")
	observe := fs.Bool("observe", true, "read fixture state after every call")
	nativeMutate := fs.Bool("native-mutate", false, "external continuation: permit Medusa corpus mutation")
	recordLineage := fs.Bool("record-lineage", true, "record patched native parent selection lineage")
	compact := fs.Bool("compact", false, "write one compact event per completed sequence")
	flushDelay := fs.Duration("flush-delay", 0, "test-only delay after search stops and before evidence flush")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if *output == "" {
		return errors.New("--output is required")
	}
	outputPath, err := filepath.Abs(*output)
	if err != nil {
		return err
	}
	if _, err := os.Stat(outputPath); err == nil {
		return fmt.Errorf("output already exists: %s", outputPath)
	}
	if args[0] == "v2-bounds" {
		lengths, err := boundedDynamicLengths(*abiType)
		if err != nil {
			return err
		}
		return writeJSON(outputPath, map[string]any{
			"schema_version": 1, "abi_type": *abiType, "lengths": lengths,
			"Lmax": v2MaxDynamicArrayLength, "Bmax": v2MaxBytesLength,
		})
	}
	var fx *fixture
	if *specPath != "" {
		switch args[0] {
		case "replay-external", "fuzz-external", "encode-suffix", "roundtrip", "decode-corpus":
		default:
			return fmt.Errorf("--spec does not support %q", args[0])
		}
		fx, err = loadSpecFixture(*specPath)
	} else if (args[0] == "replay-external" || args[0] == "fuzz-external" || args[0] == "encode-suffix" || args[0] == "roundtrip" || args[0] == "decode-corpus") && externalScenario(*fixtureID) {
		fx, err = loadExternalFixture(*fixtureID)
	} else {
		fx, err = loadFixtureProject(*fixtureID, *projectDir)
	}
	if err != nil {
		return err
	}
	switch args[0] {
	case "run-observed":
		if *corpusDir == "" || *tests < 1 || *tests > 10000 || *maxSteps < 1 || *maxSteps > 5 || *timeout <= 0 || *timeout > 5*time.Minute {
			return errors.New("run requires --corpus-dir, 1..10000 tests, 1..5 max-steps, and timeout in (0,5m]")
		}
		corpusPath, err := filepath.Abs(*corpusDir)
		if err != nil {
			return err
		}
		return runObserved(fx, runOptions{Output: outputPath, CorpusDir: corpusPath, Seed: *seed, Tests: *tests, MaxSteps: *maxSteps, Timeout: *timeout, Observe: *observe})
	case "run-campaign":
		maxTests := 10000
		if *compact {
			maxTests = 1000000
		}
		if *corpusDir == "" || *tests < 2 || *tests > maxTests || (*maxSteps != 4 && *maxSteps != 5) || *timeout <= 0 || *timeout > 5*time.Minute || *flushDelay < 0 {
			return fmt.Errorf("campaign requires --corpus-dir, 2..%d tests, --max-steps 4 or 5, timeout in (0,5m], and nonnegative flush delay", maxTests)
		}
		corpusPath, err := filepath.Abs(*corpusDir)
		if err != nil {
			return err
		}
		lineagePath := *lineageOutput
		if lineagePath != "" {
			lineagePath, err = filepath.Abs(lineagePath)
			if err != nil {
				return err
			}
			if _, err := os.Stat(lineagePath); err == nil {
				return fmt.Errorf("lineage output already exists: %s", lineagePath)
			}
		}
		eventPath, completionPath := "", ""
		if *compact {
			eventPath = *eventOutput
			if eventPath == "" {
				eventPath = strings.TrimSuffix(outputPath, filepath.Ext(outputPath)) + ".events.jsonl.gz"
			}
			completionPath = *completionOutput
			if completionPath == "" {
				completionPath = strings.TrimSuffix(outputPath, filepath.Ext(outputPath)) + ".completion.json"
			}
			for _, candidate := range []*string{&eventPath, &completionPath} {
				*candidate, err = filepath.Abs(*candidate)
				if err != nil {
					return err
				}
				if _, err := os.Stat(*candidate); err == nil {
					return fmt.Errorf("compact output already exists: %s", *candidate)
				}
			}
		}
		return runObserved(fx, runOptions{Output: outputPath, CorpusDir: corpusPath, LineageOutput: lineagePath, EventOutput: eventPath, CompletionOutput: completionPath, Seed: *seed, Tests: *tests, MaxSteps: *maxSteps, Timeout: *timeout, FlushDelay: *flushDelay, Observe: *observe, Campaign: true, RecordLineage: *recordLineage, Compact: *compact})
	case "roundtrip", "decode-corpus", "encode-candidate":
		if *input == "" {
			return errors.New("--input is required")
		}
		seq, err := readSequence(*input, fx)
		if err != nil {
			return err
		}
		if *prefixLength != 0 {
			if *prefixLength < 1 || *prefixLength > len(seq) {
				return errors.New("prefix-length is outside input sequence")
			}
			seq = seq[:*prefixLength]
		}
		if args[0] == "encode-candidate" {
			seq, err = appendCandidate(seq, fx, *argument)
			if err != nil {
				return err
			}
		}
		if args[0] == "decode-corpus" {
			return writeJSON(outputPath, sequenceSummary(seq))
		}
		_, err = writeSequence(outputPath, seq)
		return err
	case "encode-batch":
		if *input == "" {
			return errors.New("--input batch plan is required")
		}
		return encodeCandidateBatch(*input, outputPath, fx)
	case "encode-suffix":
		if *input == "" || *planPath == "" {
			return errors.New("encode-suffix requires --input and --plan")
		}
		return encodeSuffix(*input, *planPath, outputPath, fx)
	case "replay-external":
		if *input == "" {
			return errors.New("replay-external requires --input")
		}
		return replayExternal(fx, *input, outputPath)
	case "fuzz-external":
		if !fx.External {
			return errors.New("fuzz-external requires an external scenario")
		}
		limit := 2000
		if *compact && *nativeMutate && *eventOutput != "" && *completionOutput != "" {
			limit = 100000
		}
		if *corpusDir == "" || *tests < 1 || *tests > limit || *maxSteps < 1 || *maxSteps > 5 || *timeout <= 0 || *timeout > 2*time.Minute || (*compact && limit != 100000) {
			return errors.New("fuzz-external requires --corpus-dir, bounded tests, 1..5 max-steps, and timeout in (0,2m]; compact native mutation also requires --event-output and --completion-output")
		}
		corpusPath, err := filepath.Abs(*corpusDir)
		if err != nil {
			return err
		}
		return runObserved(fx, runOptions{Output: outputPath, CorpusDir: corpusPath, LineageOutput: *lineageOutput, EventOutput: *eventOutput, CompletionOutput: *completionOutput, Seed: *seed, Tests: *tests, MaxSteps: *maxSteps, Timeout: *timeout, Observe: *observe, External: true, ExternalMutations: *nativeMutate, RecordLineage: *nativeMutate && *recordLineage, Compact: *compact})
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func writeJSON(path string, value any) error {
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0644)
}
