package main

import (
	"log"
	"os"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/plugin"
)

func main() {
	log.SetOutput(os.Stderr)
	if err := pluginsdk.Serve(plugin.New()); err != nil {
		log.Fatalf("MediaCoverGenerator plugin exited with error: %v", err)
	}
}
