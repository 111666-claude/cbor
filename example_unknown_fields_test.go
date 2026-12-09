// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor_test

import (
	"encoding/hex"
	"fmt"

	"github.com/fxamacker/cbor/v2"
)

// ExampleUnknownFields shows how a struct field of type cbor.UnknownFields
// preserves CBOR map fields that the current version of the program does not
// know about, so they can be forwarded unchanged.
func ExampleUnknownFields() {
	type Config struct {
		ID    int                `cbor:"id"`
		Extra cbor.UnknownFields `cbor:",unknown"`
	}

	// a2 62 69 64 01 66 66 75 74 75 72 65 a1 61 78 02
	// { "id": 1, "future": { "x": 2 } }
	input, _ := hex.DecodeString("a26269640166667574757265a1617802")

	var cfg Config
	if err := cbor.Unmarshal(input, &cfg); err != nil {
		panic(err)
	}

	fmt.Println(cfg.ID)
	fmt.Println(hex.EncodeToString(cfg.Extra["future"]))

	// Re-encoding writes the collected "future" entry back into the same map
	// level with its original raw CBOR value.
	output, err := cbor.Marshal(cfg)
	if err != nil {
		panic(err)
	}
	fmt.Println(hex.EncodeToString(output))

	// Output:
	// 1
	// a1617802
	// a26269640166667574757265a1617802
}
