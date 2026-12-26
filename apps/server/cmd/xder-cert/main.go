// Command xder-cert creates or renews the local HTTPS CA and server certificate.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"xder-chat-bot/server/internal/localcert"
)

type ensureCertificatesFunc func(force, quiet bool) (localcert.Set, error)

func run(args []string, stderr io.Writer, ensure ensureCertificatesFunc) int {
	flags := flag.NewFlagSet("xder-cert", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	force := flags.Bool("force", false, "强制重新签发服务器证书（复用可用的本地 CA）")
	quiet := flags.Bool("quiet", false, "不输出成功信息")
	if err := flags.Parse(args); err != nil {
		fmt.Fprintf(stderr, "[cert] 参数错误：%v\n", err)
		return 1
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(stderr, "[cert] 不支持的参数：%s\n", strings.Join(flags.Args(), " "))
		return 1
	}
	if _, err := ensure(*force, *quiet); err != nil {
		fmt.Fprintf(stderr, "[cert] 证书设置失败：%v\n", err)
		return 1
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stderr, localcert.Ensure))
}
