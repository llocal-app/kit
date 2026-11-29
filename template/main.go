package main

import "llocal.app/kit"

func main() {
	app := kit.New()
	routes(app, newHub())
	app.Run()
}
