//go:build ignore

// Команда генерации protobuf-кода.
//
// Запуск: go run internal/api/grpc/generate.go
//
// Требуются protoc и плагины в PATH:
//
//	go install google.golang.org/protobuf/cmd/protoc-gen-go@latest
//	go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	includes := []string{"--proto_path=api/proto"}

	// Стандартные .proto (descriptor.proto) лежат в модуле protobuf,
	// в подкаталоге src.
	if dir := moduleDir(); dir != "" {
		includes = append(includes, "--proto_path="+filepath.Join(dir, "src"))
		includes = append(includes, "--proto_path="+dir)
	}

	arguments := append(includes,
		"--go_out=.",
		"--go_opt=module=github.com/subtotalstew/meeting-assistant",
		"--go-grpc_out=.",
		"--go-grpc_opt=module=github.com/subtotalstew/meeting-assistant",
		"api/proto/meeting/v1/meeting.proto",
	)

	cmd := exec.Command("protoc", arguments...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "генерация protobuf: %v\n", err)
		os.Exit(1)
	}
}

// moduleDir возвращает каталог модуля protobuf в кэше.
func moduleDir() string {
	output, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "google.golang.org/protobuf").Output()
	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(output))
}
