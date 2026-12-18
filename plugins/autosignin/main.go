package main

import (
	"log"
	"os"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

func main() {
	if err := pluginsdk.Serve(newAutoSignInPlugin()); err != nil {
		log.Println(err)
		os.Exit(1)
	}
}
