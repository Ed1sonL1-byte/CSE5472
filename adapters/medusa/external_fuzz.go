package main

import (
	"os"

	compilationTypes "github.com/crytic/medusa/compilation/types"
)

const forceSendContract = "ForceSend"

func externalFuzzerCompilation(fx *fixture) (compilationTypes.Compilation, error) {
	compilation := compilationTypes.NewCompilation()
	source, err := os.ReadFile(fx.SourcePath)
	if err != nil {
		return *compilation, err
	}
	compilation.SourceCode[fx.SourcePath] = source
	compilation.SourceIdToPath[0] = fx.SourcePath
	compilation.SourcePathToArtifact[fx.SourcePath] = compilationTypes.SourceArtifact{
		Ast: map[string]any{},
		Contracts: map[string]compilationTypes.CompiledContract{
			fx.Contract: {
				Abi:             fx.ABI,
				InitBytecode:    append([]byte(nil), fx.Init...),
				RuntimeBytecode: append([]byte(nil), fx.Runtime...),
				Kind:            compilationTypes.ContractKindContract,
			},
		},
		SourceUnitId: 0,
	}
	nextSourceID := 1
	if fx.HelperContract != "" {
		helperSource, err := os.ReadFile(fx.HelperSourcePath)
		if err != nil {
			return *compilation, err
		}
		compilation.SourceCode[fx.HelperSourcePath] = helperSource
		compilation.SourceIdToPath[nextSourceID] = fx.HelperSourcePath
		compilation.SourcePathToArtifact[fx.HelperSourcePath] = compilationTypes.SourceArtifact{
			Ast: map[string]any{},
			Contracts: map[string]compilationTypes.CompiledContract{
				fx.HelperContract: {
					Abi: fx.HelperABI, InitBytecode: append([]byte(nil), fx.HelperInit...),
					RuntimeBytecode: append([]byte(nil), fx.HelperRuntime...),
					Kind:            compilationTypes.ContractKindContract,
				},
			},
			SourceUnitId: nextSourceID,
		}
		nextSourceID++
	}
	if fx.ERC20Contract != "" {
		tokenSource, err := os.ReadFile(fx.ERC20SourcePath)
		if err != nil {
			return *compilation, err
		}
		compilation.SourceCode[fx.ERC20SourcePath] = tokenSource
		compilation.SourceIdToPath[nextSourceID] = fx.ERC20SourcePath
		compilation.SourcePathToArtifact[fx.ERC20SourcePath] = compilationTypes.SourceArtifact{
			Ast: map[string]any{},
			Contracts: map[string]compilationTypes.CompiledContract{
				fx.ERC20Contract: {
					Abi: fx.ERC20ABI, InitBytecode: append([]byte(nil), fx.ERC20Init...),
					RuntimeBytecode: append([]byte(nil), fx.ERC20Runtime...),
					Kind:            compilationTypes.ContractKindContract,
				},
			},
			SourceUnitId: nextSourceID,
		}
		nextSourceID++
	}
	if len(fx.ForceSendInit) > 0 {
		helperSource, err := os.ReadFile(fx.ForceSendSourcePath)
		if err != nil {
			return *compilation, err
		}
		compilation.SourceCode[fx.ForceSendSourcePath] = helperSource
		compilation.SourceIdToPath[nextSourceID] = fx.ForceSendSourcePath
		compilation.SourcePathToArtifact[fx.ForceSendSourcePath] = compilationTypes.SourceArtifact{
			Ast: map[string]any{},
			Contracts: map[string]compilationTypes.CompiledContract{
				forceSendContract: {
					Abi:          fx.ForceSendABI,
					InitBytecode: append([]byte(nil), fx.ForceSendInit...),
					Kind:         compilationTypes.ContractKindContract,
				},
			},
			SourceUnitId: nextSourceID,
		}
	}
	return *compilation, nil
}
