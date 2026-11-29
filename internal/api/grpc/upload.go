package grpc

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/google/uuid"
)

// DiskUploader сохраняет присланные файлы в каталог на сервере.
//
// Файл получает случайное имя: сервер не доверяет имени от клиента, а путь
// в итоге попадает в domain.Meeting.SourcePath, по которому работает воркер.
type DiskUploader struct {
	dir string
}

// NewDiskUploader создаёт загрузчик. Каталог создаётся, если его нет.
func NewDiskUploader(dir string) (*DiskUploader, error) {
	if dir == "" {
		return nil, fmt.Errorf("не указан каталог для загруженных файлов")
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("подготовка каталога %s: %w", dir, err)
	}

	return &DiskUploader{dir: dir}, nil
}

// Save записывает поток в файл и возвращает его полный путь.
//
// Расширение исходного имени сохраняется: по нему сервис проверяет формат,
// а speech-клиент определяет MIME.
func (d *DiskUploader) Save(ctx context.Context, fileName string, content io.Reader) (string, error) {
	extension := filepath.Ext(filepath.Base(fileName))
	target := filepath.Join(d.dir, uuid.NewString()+extension)

	file, err := os.Create(target)
	if err != nil {
		return "", fmt.Errorf("создание файла загрузки: %w", err)
	}

	if _, err := io.Copy(file, content); err != nil {
		_ = file.Close()
		_ = os.Remove(target)
		return "", fmt.Errorf("запись файла загрузки: %w", err)
	}

	if err := file.Close(); err != nil {
		_ = os.Remove(target)
		return "", fmt.Errorf("закрытие файла загрузки: %w", err)
	}

	// Отмена запроса до конца копирования оставила бы мусор на диске.
	if err := ctx.Err(); err != nil {
		_ = os.Remove(target)
		return "", fmt.Errorf("загрузка прервана: %w", err)
	}

	return target, nil
}
