package main

import "fmt"

func boundedDynamicLengths(kind string) ([]int, error) {
	maximum := -1
	switch kind {
	case "address[]", "uint256[]", "int256[]", "bytes32[]":
		maximum = v2MaxDynamicArrayLength
	case "bytes", "string":
		maximum = v2MaxBytesLength
	default:
		return nil, fmt.Errorf("unsupported bounded dynamic ABI type %s", kind)
	}
	lengths := make([]int, maximum+1)
	for length := range lengths {
		lengths[length] = length
	}
	return lengths, nil
}

func firstSatisfiableDynamicLength(kind string, attempt func(int) (bool, error)) (int, error) {
	lengths, err := boundedDynamicLengths(kind)
	if err != nil {
		return -1, err
	}
	for _, length := range lengths {
		satisfiable, err := attempt(length)
		if err != nil {
			return -1, fmt.Errorf("%s length %d: %w", kind, length, err)
		}
		if satisfiable {
			return length, nil
		}
	}
	return -1, fmt.Errorf("%s has no satisfiable model within its frozen bound", kind)
}
