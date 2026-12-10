//go:build unix

package session

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"
	"golang.org/x/sys/unix"
)

// The test binary doubles as the helper program: with AGENTTERM_HELPER=1 in
// its environment it runs the mode named by its first argument.
func init() {
	if os.Getenv("AGENTTERM_HELPER") != "1" {
		return
	}
	helper(os.Args[1:])
	os.Exit(0)
}

func helperArgv(args ...string) ([]string, []string) {
	// The race runtime otherwise sleeps a second at exit.
	return append([]string{os.Args[0]}, args...), []string{"AGENTTERM_HELPER=1", "GORACE=atexit_sleep_ms=0"}
}

func helper(args []string) {
	mode := ""
	if len(args) > 0 {
		mode = args[0]
	}
	switch mode {
	case "print": // print the arguments, one per line, and wait for input
		for _, a := range args[1:] {
			fmt.Println(a)
		}
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	case "echo": // print each input line back
		fmt.Println("ready")
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			fmt.Printf("got:%s\n", sc.Text())
			if sc.Text() == "quit" {
				return
			}
		}
	case "size": // report the window size, again on SIGWINCH
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGWINCH)
		for i := 0; ; i++ {
			ws, err := unix.IoctlGetWinsize(0, unix.TIOCGWINSZ)
			if err != nil {
				fmt.Println("error", err)
				os.Exit(1)
			}
			fmt.Printf("\x1b[H\x1b[2Jsize %d: %dx%d %dx%d\n", i, ws.Col, ws.Row, ws.Xpixel, ws.Ypixel)
			<-ch
		}
	case "env":
		for _, k := range []string{"TERM", "COLORTERM", "TERM_PROGRAM", "LANG", "COLUMNS", "LINES", "EXTRA"} {
			fmt.Printf("%s=%s\n", k, os.Getenv(k))
		}
		v, ok := os.LookupEnv("AGENTTERM_SECRET")
		fmt.Printf("secret=%q,%v\n", v, ok)
	case "exit":
		code, _ := strconv.Atoi(args[1])
		fmt.Println("bye")
		os.Exit(code)
	case "kill": // die by SIGTERM
		fmt.Println("dying")
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
		time.Sleep(10 * time.Second)
	case "linger": // hold the terminal for a while, surviving the hangup
		signal.Ignore(syscall.SIGHUP)
		time.Sleep(3 * time.Second)
	case "orphan": // leave a child holding the terminal, then exit
		cmd := exec.Command(os.Args[0], "linger")
		cmd.Env = os.Environ()
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			fmt.Println("start:", err)
			os.Exit(1)
		}
		fmt.Println("parent leaving")
	case "hupignore":
		signal.Ignore(syscall.SIGHUP)
		fmt.Println("ignoring")
		time.Sleep(time.Minute)
	case "dsr": // ask the terminal for the cursor position
		st, err := term.MakeRaw(0)
		if err != nil {
			fmt.Println("raw:", err)
			os.Exit(1)
		}
		fmt.Print("abc\x1b[6n")
		var reply []byte
		b := make([]byte, 1)
		for len(reply) < 32 {
			if _, err := os.Stdin.Read(b); err != nil {
				break
			}
			reply = append(reply, b[0])
			if b[0] == 'R' {
				break
			}
		}
		_ = term.Restore(0, st)
		fmt.Printf("\r\nreply=%q\r\n", reply)
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	default:
		fmt.Println("unknown helper mode", mode)
		os.Exit(2)
	}
}
