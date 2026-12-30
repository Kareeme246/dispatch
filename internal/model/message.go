package model

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxMessageBytes = 16 << 10

var ErrMessageTooLong = fmt.Errorf("the message is over the limit of %d bytes", MaxMessageBytes)

var messageLineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func CleanMessage(text string) (string, error) {
	text, err := CleanMessagePart(text)
	switch {
	case err != nil:
		return "", err
	case strings.TrimSpace(text) == "":
		return "", errors.New("the message is empty")
	case len(text) > MaxMessageBytes:
		return "", ErrMessageTooLong
	}
	return text, nil
}

func CleanMessagePart(text string) (string, error) {
	text = messageLineEnds.Replace(text)
	if !utf8.ValidString(text) {
		return "", errors.New("the message is not valid UTF-8 text")
	}
	for _, r := range text {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return "", fmt.Errorf("the message contains the control character %U, which could act as a key press", r)
		}
	}
	return text, nil
}
