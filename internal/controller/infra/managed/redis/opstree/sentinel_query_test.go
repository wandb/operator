package opstree

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// readRESPCommand reads one RESP array of bulk strings.
func readRESPCommand(reader *bufio.Reader) ([]string, error) {
	header, err := reader.ReadString('\n')
	if err != nil {
		return nil, err
	}
	count, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(header, "*")))
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, count)
	for i := 0; i < count; i++ {
		length, err := reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		size, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(length, "$")))
		if err != nil {
			return nil, err
		}
		value := make([]byte, size+2)
		if _, err := io.ReadFull(reader, value); err != nil {
			return nil, err
		}
		args = append(args, string(value[:size]))
	}
	return args, nil
}

// fakeSentinel answers SENTINEL GET-MASTER-ADDR-BY-NAME for one master group
// and, like a real sentinel, rejects commands it does not serve.
func fakeSentinel(group, masterIP string) string {
	GinkgoHelper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(listener.Close)

	serve := func(conn net.Conn) {
		defer func() { _ = conn.Close() }()
		reader := bufio.NewReader(conn)
		for {
			args, err := readRESPCommand(reader)
			if err != nil {
				return
			}
			reply := fmt.Sprintf("-ERR unknown command '%s'\r\n", args[0])
			if len(args) == 3 && strings.EqualFold(args[0], "sentinel") && strings.EqualFold(args[1], "get-master-addr-by-name") {
				reply = "*-1\r\n"
				if args[2] == group {
					reply = fmt.Sprintf("*2\r\n$%d\r\n%s\r\n$4\r\n6379\r\n", len(masterIP), masterIP)
				}
			}
			if _, err := conn.Write([]byte(reply)); err != nil {
				return
			}
		}
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serve(conn)
		}
	}()
	return listener.Addr().String()
}

var _ = Describe("Redis Sentinel master query", func() {
	It("returns the master address a sentinel advertises", func() {
		addr := fakeSentinel("gorilla", "10.0.0.7")
		Expect(querySentinelMaster(context.Background(), addr, "gorilla")).To(Equal("10.0.0.7"))
	})

	It("fails for a master group the sentinel does not monitor", func() {
		addr := fakeSentinel("gorilla", "10.0.0.7")
		_, err := querySentinelMaster(context.Background(), addr, "other")
		Expect(err).To(MatchError(ContainSubstring(`no master registered for "other"`)))
	})

	It("fails when the sentinel is unreachable", func() {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())
		addr := listener.Addr().String()
		Expect(listener.Close()).To(Succeed())

		_, err = querySentinelMaster(context.Background(), addr, "gorilla")
		Expect(err).To(HaveOccurred())
	})
})
