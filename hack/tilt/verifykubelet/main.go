// Command verifykubelet checks the direct kubelet scrapes of Tilt's telemetry stack.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"time"

	"github.com/wandb/operator/pkg/kubeletverify"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

func main() {
	cluster := flag.String("context", "", "Kubernetes context (required)")
	namespace := flag.String("namespace", "wandb", "telemetry namespace")
	strict := flag.Bool("require-volume-stats", false, "fail if no volume availability series are present")
	flag.Parse()
	if *cluster == "" || *namespace == "" {
		flag.Usage()
		os.Exit(2)
	}
	config, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(clientcmd.NewDefaultClientConfigLoadingRules(), &clientcmd.ConfigOverrides{CurrentContext: *cluster}).ClientConfig()
	if err != nil {
		log.Fatal(err)
	}
	client, err := kubernetes.NewForConfig(config)
	if err != nil {
		log.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if err := kubeletverify.Verify(ctx, client, *namespace, *strict); err != nil {
		log.Fatal(err)
	}
}
