package center

import "github.com/integrated-recorder/source.soop/internal/grid/wirehash"

func wireHash(data []byte) [16]byte { return wirehash.Sum(data) }
