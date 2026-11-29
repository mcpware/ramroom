package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

// hog is `ramroom _hog`: a test job that eats RAM on purpose (spec-ramd-go
// §9.2), so tests need no Python. It touches every page so the memory is
// really resident.
func hog(args []string) int {
	fs := flag.NewFlagSet("_hog", flag.ContinueOnError)
	mb := fs.Int("mb", 100, "MB to allocate")
	rate := fs.Int("rate", 0, "MB per second (0 = all at once)")
	hold := fs.Float64("hold", 5, "seconds to hold after allocating")
	children := fs.Int("children", 0, "also start this many child hogs with the same settings")
	depth := fs.Int("depth", 1, "children start grandchildren down to this depth")
	saveFile := fs.String("on-term-write", "", "on SIGTERM / Ctrl+Break write this file and exit 0 (a checkpoint)")
	steps := fs.Int("progress", 0, "while holding, print a tqdm-style bar this many times, \r between updates (spec-ramd-go §12.5 tests)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	var kids []*exec.Cmd
	if *children > 0 && *depth > 0 {
		self, _ := os.Executable()
		for i := 0; i < *children; i++ {
			c := exec.Command(self, "_hog", "--mb", strconv.Itoa(*mb), "--rate", strconv.Itoa(*rate),
				"--hold", fmt.Sprint(*hold), "--children", strconv.Itoa(*children), "--depth", strconv.Itoa(*depth-1))
			c.Stdout, c.Stderr = os.Stdout, os.Stderr
			if err := c.Start(); err == nil {
				kids = append(kids, c)
			}
		}
	}
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	var blocks [][]byte
	step := *mb
	if *rate > 0 {
		step = *rate
	}
	got := 0
	for got < *mb {
		n := step
		if got+n > *mb {
			n = *mb - got
		}
		b := make([]byte, n<<20)
		for i := 0; i < len(b); i += 4096 {
			b[i] = 1
		}
		blocks = append(blocks, b)
		got += n
		if *rate > 0 && got < *mb {
			select {
			case <-sigs:
				return onTerm(*saveFile, got)
			case <-time.After(time.Second):
			}
		}
	}
	fmt.Fprintf(os.Stderr, "_hog pid %d holding %d MB\n", os.Getpid(), got)
	if *steps > 0 {
		each := time.Duration(*hold / float64(*steps) * float64(time.Second))
		for i := 1; i <= *steps; i++ {
			select {
			case <-sigs:
				return onTerm(*saveFile, got)
			case <-time.After(each):
			}
			left := int(each.Seconds() * float64(*steps-i))
			fmt.Fprintf(os.Stderr, "%3d%%|bar| %d/%d [00:%02d<%02d:%02d]\r", i*100 / *steps, i, *steps, i, left/60, left%60)
		}
		fmt.Fprintln(os.Stderr)
	} else {
		select {
		case <-sigs:
			return onTerm(*saveFile, got)
		case <-time.After(time.Duration(*hold * float64(time.Second))):
		}
	}
	for _, k := range kids {
		k.Wait()
	}
	_ = blocks
	return 0
}

func onTerm(saveFile string, got int) int {
	if saveFile != "" {
		os.WriteFile(saveFile, []byte(fmt.Sprintf("saved at %d MB\n", got)), 0o644)
		return 0
	}
	return 143
}
