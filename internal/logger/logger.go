package logger

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"
)

func Init(logDir string, prefix string) (*log.Logger, *os.File, error) {
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return nil, nil, err
	}

	filename := fmt.Sprintf("%s_%s.log", prefix, time.Now().Format("2006-01-02_15-04-05"))
	fullPath := filepath.Join(logDir, filename)

	file, err := os.OpenFile(fullPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return nil, nil, err
	}

	// Schrijf tegelijk naar PowerShell/Tabby én het logbestand
	multiWriter := io.MultiWriter(os.Stdout, file)
	l := log.New(multiWriter, "", log.Ldate|log.Ltime)

	l.Printf("Logbestand aangemaakt: %s", fullPath)
	return l, file, nil
}