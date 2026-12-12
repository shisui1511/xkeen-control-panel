//go:build !rtcover

package main

func rtcoverStart() func() {
	return func() {}
}
