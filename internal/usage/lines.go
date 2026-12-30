package usage

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
)

const firstLook = 256 << 10

func eachLine(path string, visit func(line []byte)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReaderSize(f, firstLook)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			visit(line)
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func firstLine(path string, visit func(line []byte)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	line, err := bufio.NewReader(f).ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	visit(line)
	return nil
}

func fromEnd(path string, visit func(line []byte) (done bool)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	unread := info.Size()
	var tail []byte
	for size := int64(firstLook); unread > 0; size *= 2 {
		size = min(size, unread)
		chunk := make([]byte, size, size+int64(len(tail)))
		if _, err := f.ReadAt(chunk, unread-size); err != nil {
			return err
		}
		unread -= size
		tail = append(chunk, tail...)
		for {
			cut := bytes.LastIndexByte(bytes.TrimRight(tail, "\n"), '\n')
			if cut < 0 {
				break
			}
			if visit(tail[cut+1:]) {
				return nil
			}
			tail = tail[:cut+1]
		}
	}
	if len(tail) > 0 {
		visit(tail)
	}
	return nil
}
