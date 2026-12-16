module github.com/vilox-io/vilox

go 1.26.0

require (
	github.com/andybalholm/brotli v1.2.0
	github.com/bufbuild/protocompile v0.14.1
	github.com/klauspost/compress v1.20.2
	golang.org/x/net v0.59.0
	google.golang.org/protobuf v1.36.8
)

require (
	golang.org/x/sync v0.23.0 // indirect
	golang.org/x/text v0.42.0 // indirect
)

ignore (
	./dist
	./node_modules
	./work
)
