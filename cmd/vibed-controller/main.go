// Command vibed-controller runs the VibedApp reconciler. The bootstrap lives in
// pkg/controllerapp so out-of-tree controller builds (with extra runtime
// backends) can reuse it.
package main

import "github.com/vibed-project/vibeD/pkg/controllerapp"

func main() { controllerapp.Main() }
