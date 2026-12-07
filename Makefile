.PHONY: build test vet fmt example run serve demo clean

BIN := bin/chlorinecalc
PKG := ./cmd/chlorinecalc

build:
	go build -o $(BIN) $(PKG)

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w cmd internal

example: build
	$(BIN) example -out examples/network.json

run: build
	$(BIN) calc -in examples/network.json -out examples/result_example.json

serve: build
	$(BIN) serve -addr ":8080"

# 重新生成全部示例输入与结果（标准 / 夏季高压 / 冲突）
demo: build example
	$(BIN) calc -in examples/network.json        -out examples/result_example.json
	$(BIN) calc -in examples/network_stress.json -out examples/result_stress.json
	$(BIN) calc -in examples/network_conflict.json -out examples/result_conflict.json

clean:
	rm -rf bin
