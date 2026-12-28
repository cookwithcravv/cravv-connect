package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"github.com/cookwithcravv/cravv-connect/internal/hello"
)

// promptLengths are the text lengths to try: a prompt that Windows cuts off
// could hide part of what the person approves.
var promptLengths = []int{300, 450, 600}

const lastWordLength = 6

func checkLongPrompts(r *results) {
	fmt.Print(`
Check 4 of 4 (optional): long texts in the Windows Hello prompt
Three prompts appear one after the other, each with a longer text. Read each
one to its very last word, scroll if you have to, and remember that word. Then
approve or cancel, both are fine. If your face approves it before you can read
it, cover the camera first.
Press Enter to start, or type s and Enter to skip: `)
	if s, ok := line(); !ok || strings.EqualFold(s, "s") {
		return
	}
	asker := hello.New()
	for i, length := range promptLengths {
		if i > 0 {
			fmt.Print("Press Enter for the next prompt.")
			if !readLine() {
				return
			}
		}
		number, last, err := randomParts()
		if err != nil {
			r.long = append(r.long, fmt.Sprintf("%d characters: failed (%s)", length, describe(err)))
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), promptTimeout)
		start := time.Now()
		err = asker.Ask(ctx, longText(length, number, last))
		took := time.Since(start)
		cancel()
		shown := fmt.Sprintf("%d characters: %s", length, helloResult(err, took))
		if err != nil && !errors.Is(err, hello.ErrCancelled) {
			r.long = append(r.long, shown)
			fmt.Println("Result:", shown)
			return // there was no prompt to read
		}
		// A PIN typed while the prompt did not have the focus must not count as
		// the answer.
		_ = windows.FlushConsoleInputBuffer(windows.Handle(os.Stdin.Fd()))
		fmt.Print("Type the last word you could see (just Enter if you could not read it): ")
		typed, _ := line()
		scrolled := choose("Did you have to scroll to see it? (y = yes, n = no, x = the text could not be scrolled): ",
			map[string]string{"y": "yes", "n": "no", "x": "could not scroll"})
		r.long = append(r.long, shown+"; last word seen: "+lastWordResult(typed, last)+"; scrolled: "+scrolled)
	}
}

// randomParts returns what cannot be guessed about a text: its number and its
// last word, in letters that are not mistaken for others.
func randomParts() (number, last string, err error) {
	n, err := rand.Int(rand.Reader, big.NewInt(10000))
	if err != nil {
		return "", "", err
	}
	const letters = "ABCDEFGHJKLMNPRTUVWXY"
	word := make([]byte, lastWordLength)
	for i := range word {
		c, err := rand.Int(rand.Reader, big.NewInt(int64(len(letters))))
		if err != nil {
			return "", "", err
		}
		word[i] = letters[c.Int64()]
	}
	return fmt.Sprintf("%04d", n.Int64()), string(word), nil
}

// longText is exactly length characters long: the number, then word1 word2
// and so on, then last. The final numbered word is stretched to fit.
func longText(length int, number, last string) string {
	var b strings.Builder
	b.WriteString("Number " + number + ".")
	room := length - len(last) - 1
	for i := 1; ; i++ {
		word := " word" + strconv.Itoa(i)
		if b.Len()+len(word) > room {
			break
		}
		b.WriteString(word)
	}
	b.WriteString(strings.Repeat(".", room-b.Len()))
	return b.String() + " " + last
}

// lastWordResult never repeats what was typed, which could be anything. Only
// the number of a numbered word is kept: it tells where the text was cut.
func lastWordResult(typed, last string) string {
	typed = strings.TrimRight(strings.TrimSpace(typed), ".")
	if strings.EqualFold(typed, last) {
		return "matched"
	}
	if n, ok := strings.CutPrefix(strings.ToLower(typed), "word"); ok {
		if i, err := strconv.Atoi(n); err == nil && i > 0 && i < 1000 {
			return fmt.Sprintf("did not match, stopped at word %d", i)
		}
	}
	if typed == "" {
		return "none"
	}
	return "did not match"
}
