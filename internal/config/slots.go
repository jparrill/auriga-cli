package config

import (
	"fmt"

	"github.com/spf13/viper"
)

// SlotPort is shared by inference backends; backend choice does not add ports.
func SlotPort(slot int) int {
	if p := viper.GetInt(fmt.Sprintf("llama_server.slot_%d_port", slot)); p > 0 {
		return p
	}
	if slot == 2 {
		return 8091
	}
	return 8090
}
