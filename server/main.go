// Command kandev-plugin-windshift is the backend of the Windshift plugin for
// Kandev. Kandev spawns it as a gRPC subprocess; pluginsdk.Serve owns the
// transport.
package main

import "github.com/kdlbs/kandev/pluginsdk"

func main() {
	pluginsdk.Serve(newWindshiftPlugin())
}
