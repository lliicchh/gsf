package main

import (
	"fmt"

	"server-base/network"
)

func main() {
	h := &GameHandler{rooms: &RoomManager{}}

	server, err := network.NewServer(":8901", h)
	if err != nil {
		panic(err)
	}

	fmt.Println("Server started :8901")

	if err := server.Start(); err != nil {
		panic(err)
	}
}
