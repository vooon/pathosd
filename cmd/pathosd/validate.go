package main

import (
	"fmt"
	"os"

	"github.com/vooon/pathosd/internal/config"
)

type ValidateCmd struct {
	Config string `help:"Path to configuration file." short:"c" type:"existingfile" required:"" env:"PATHOSD_CONFIG"`
}

func (v *ValidateCmd) Run() error {
	cfg, err := config.Load(v.Config)
	if err != nil {
		return fmt.Errorf("validation failed: %w", err)
	}

	for _, w := range config.Warnings(cfg) {
		fmt.Fprintln(os.Stderr, "warning: "+w)
	}
	fmt.Println("configuration is valid")
	return nil
}
