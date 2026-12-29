// Command kindcerts approves initial kubelet serving requests during Kind setup.
package main

import (
	"context"
	"io"
	"log"
	"os"
	"strconv"

	"github.com/wandb/operator/pkg/kindcerts"
)

func main() {
	if len(os.Args) != 3 || os.Args[1] == "" {
		log.Fatal("usage: kind get kubeconfig --name NAME | kindcerts NAME WORKERS")
	}
	workers, err := strconv.Atoi(os.Args[2])
	if err != nil || workers < 0 {
		log.Fatal("invalid worker count")
	}
	data, err := io.ReadAll(os.Stdin)
	if err != nil || len(data) == 0 {
		log.Fatal("missing Kind kubeconfig")
	}
	if err := kindcerts.Bootstrap(context.Background(), data, os.Args[1], workers); err != nil {
		log.Fatal(err)
	}
}
