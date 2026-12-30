// SPDX-License-Identifier: GPL-2.0-only
// Copyright (C) 2026, Shu De Zheng <imchuncai@gmail.com>. All Rights Reserved.

package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	client "github.com/imchuncai/umem-cache-client-Go"
	"github.com/imchuncai/umem-cache-client-Go/proto"
)

func parseConfig() (client.Config, error) {
	timeout := flag.Int("timeout", 2, "timeout seconds, default 2 seconds")
	tlsKey := flag.String("tls-key", "", `tls key (default "")`)
	tlsCert := flag.String("tls-cert", "", `tls cert (default "")`)
	tlsCaCert := flag.String("tls-ca-cert", "", `tls ca cert (default "")`)
	flag.Parse()

	tlsFull := *tlsKey != "" && *tlsCert != "" && *tlsCaCert != ""
	tlsEmpty := *tlsKey == "" && *tlsCert == "" && *tlsCaCert == ""
	if tlsFull == tlsEmpty {
		return client.Config{}, errors.New("bad tls config")
	}

	var tlsConfig *tls.Config
	if tlsFull {
		cert, err := tls.LoadX509KeyPair(*tlsCert, *tlsKey)
		if err != nil {
			return client.Config{}, fmt.Errorf("load tls-key and tls-cert failed: %w", err)
		}

		caCert, err := os.ReadFile(*tlsCaCert)
		if err != nil {
			return client.Config{}, fmt.Errorf("load tls-ca-cert failed: %w", err)
		}

		caCertPool := x509.NewCertPool()
		caCertPool.AppendCertsFromPEM(caCert)
		tlsConfig = &tls.Config{
			Certificates: []tls.Certificate{cert},
			RootCAs:      caCertPool,
		}
	}
	return client.Config{time.Duration(*timeout) * time.Second, 0, tlsConfig}, nil
}

func usage() {
	fmt.Printf(`
Usage:
  umem-cache-ctl [-tls-key <path> -tls-cert <path> -tls-ca-cert <path>]
                 [-timeout <seconds>] <init|change|config|leader|cluster|
		 cluster-volatile|stat|stats|tls-reinit|warmup>
		 <address...>

Example:
  umem-cache-ctl stat [::1]:10047

WARNING:
  The warmup command is stupid, don't use it unless you know what you're doing.
`)
}

func printError(err error) {
	fmt.Fprintf(os.Stderr, "\033[31m[ERROR]\033[0m %s\n", err.Error())
}

func __cluster(addresses []string, config client.Config) (client.Cluster, error) {
	c, err := client.New(config, addresses...)
	if err != nil {
		return client.Cluster{}, fmt.Errorf("new client failed: %w", err)
	}
	defer c.Close()

	return c.Cluster()
}

func stats(clients []*client.StatsClient) []proto.Stats {
	all := make([]proto.Stats, 0, len(clients))
	for _, client := range clients {
		all = append(all, client.Stats()...)
	}
	return all
}

func align(list []string) []string {
	var max int
	for _, v := range list {
		if len(v) > max {
			max = len(v)
		}
	}

	ret := make([]string, len(list))
	for i, v := range list {
		ret[i] = strings.Repeat(" ", max-len(v)) + v
	}
	return ret
}

func __printStats(now time.Time, nodes int, old, new []proto.Stats) {
	var alive, connects, disconnects, hits, misses, dels, deltaHits, deltaMisses, deltaDels uint64
	for i := range old {
		if new[i].Error != nil {
			continue
		}
		alive++
		if old[i].Error != nil {
			continue
		}

		connects += new[i].Connects
		disconnects += new[i].Disconnects

		hits += new[i].Hits
		misses += new[i].Misses
		dels += new[i].Dels

		delta := new[i].StatNanoseconds - old[i].StatNanoseconds
		deltaHits += ((new[i].Hits-old[i].Hits)*1000000000*10/delta + 5) / 10
		deltaMisses += ((new[i].Misses-old[i].Misses)*1000000000*10/delta + 5) / 10
		deltaDels += ((new[i].Dels-old[i].Dels)*1000000000*10/delta + 5) / 10
	}
	gets := hits + misses
	deltaGets := deltaHits + deltaMisses

	c1 := align([]string{
		strconv.FormatUint(gets, 10),
		strconv.FormatUint(hits, 10),
		strconv.FormatUint(dels, 10),
		fmt.Sprintf("   %.02f%%", float64(hits*100)/float64(gets)),
	})
	c2 := align([]string{
		strconv.FormatUint(deltaGets, 10) + "/s",
		strconv.FormatUint(deltaHits, 10) + "/s",
		strconv.FormatUint(deltaDels, 10) + "/s",
		fmt.Sprintf("%.02f%%", float64(deltaHits*100)/float64(deltaGets)),
	})
	c3 := align([]string{
		strconv.FormatUint(connects, 10),
		strconv.FormatUint(disconnects, 10),
		strconv.FormatUint(connects-disconnects, 10),
	})
	fmt.Printf("\033[%dA"+
		"\033[2Kstats - %s,   %d nodes,   %d / %d workers\n"+
		"\033[2Kgets:    %s   %s      connects:   %s\n"+
		"\033[2Khits:    %s   %s   disconnects:   %s\n"+
		"\033[2Kdels:    %s   %s   connections:   %s\n"+
		"\033[2Khit_rate:%s   %s\n",
		5,
		now.Format("15:04:05"), nodes, alive, len(old),
		c1[0], c2[0], c3[0],
		c1[1], c2[1], c3[1],
		c1[2], c2[2], c3[2],
		c1[3], c2[3],
	)
}

func printStats(clients []*client.StatsClient) {
	fmt.Printf("\n\n\n\n\n")
	old := stats(clients)
	ticker := time.NewTicker(2 * time.Second)
	for {
		now := <-ticker.C
		new := stats(clients)
		__printStats(now, len(clients), old, new)
		old = new
	}
}

func communicate(conn net.Conn, req []byte, res []byte) error {
	_, err := conn.Write(req)
	if err != nil {
		return fmt.Errorf("Write failed: %w", err)
	}

	_, err = conn.Read(res)
	if err != nil {
		return fmt.Errorf("Read failed: %w", err)
	}

	return nil
}

func __set(deadline time.Time, address string, size uint64, config *tls.Config) (bool, error) {
	var err error
	var conn net.Conn
	tcpDialer := net.Dialer{Deadline: deadline}
	if config == nil {
		conn, err = tcpDialer.Dial("tcp6", address)
	} else {
		dialer := tls.Dialer{Config: config, NetDialer: &tcpDialer}
		conn, err = dialer.Dial("tcp6", address)
	}
	if err != nil {
		return false, fmt.Errorf("dial failed: %w", err)
	}
	defer conn.Close()

	res := make([]byte, 1)
	err = communicate(conn, make([]byte, 8), res)
	if err != nil {
		return false, fmt.Errorf("connect thread 0 failed: %w", err)
	}

	req := make([]byte, 2)
	req[0] = 1
	err = communicate(conn, req, res)
	if err != nil {
		return false, fmt.Errorf("Del failed: %w", err)
	}

	req[0] = 0
	res = make([]byte, 9)
	err = communicate(conn, req, res)
	if err != nil {
		return false, fmt.Errorf("Get failed: %w", err)
	}
	if res[8] == 1 {
		return false, nil
	}

	req = make([]byte, 8)
	binary.LittleEndian.PutUint64(req, size)
	_, err = conn.Write(req)
	if err != nil {
		return false, fmt.Errorf("Set failed: %w", err)
	}

	return true, nil
}

func warmup(deadline time.Time, address string, config client.Config) error {
	conf, err := client.AdminConfig(deadline, address, config.TLSConfig)
	if err != nil {
		return fmt.Errorf("request config failed: %w", err)
	}

	size := conf.MemLimit / uint64(conf.ThreadNR)
	for {
		ok, err := __set(deadline, address, size, config.TLSConfig)
		if err != nil {
			return err
		}

		if ok {
			return nil
		}
	}
}

func sizeString(v uint64) string {
	if v >= 1<<40 {
		return fmt.Sprintf("%dt", v>>40)
	} else if v >= 1<<30 {
		return fmt.Sprintf("%dg", v>>30)
	} else if v >= 1<<20 {
		return fmt.Sprintf("%dm", v>>20)
	} else if v >= 1<<10 {
		return fmt.Sprintf("%dk", v>>10)
	} else {
		return fmt.Sprintf("%db", v)
	}
}

func main() {
	flag.Usage = usage

	config, err := parseConfig()
	if err != nil {
		printError(err)
		return
	}

	args := flag.Args()
	if len(args) <= 0 {
		usage()
		return
	}

	deadline := time.Now().Add(config.Timeout)
	addresses := args[1:]
	if len(addresses) == 0 {
		usage()
		return
	}

	switch args[0] {
	case "init":
		err := client.AdminInitCluster(deadline, addresses, config.TLSConfig)
		if err != nil {
			printError(err)
			return
		}
		fmt.Println("Success!")
	case "change":
		err := client.AdminChangeCluster(deadline, addresses, config.TLSConfig)
		if err != nil {
			printError(err)
			return
		}
		fmt.Println("Success! But you still have to confirm it using the `cluster` command.")
	case "config":
		conf, err := client.AdminConfig(deadline, addresses[0], config.TLSConfig)
		if err != nil {
			printError(err)
			return
		}

		fmt.Printf("Version:         %d\n"+
			"MemLimit:        %s\n"+
			"ThreadNR:        %d\n"+
			"TCPTimeout:      %dms\n"+
			"MaxConn:         %d\n"+
			"Raft:            %t\n"+
			"JoinedCluster:   %t\n"+
			"Admin:           %t\n"+
			"WarmedUp:        %t\n",
			conf.Version,
			sizeString(conf.MemLimit),
			conf.ThreadNR,
			conf.TCPTimeout,
			conf.MaxConn,
			conf.Raft,
			conf.JoinedCluster,
			conf.Admin,
			conf.WarmedUp)
	case "leader":
		leader, err := client.AdminLeader(deadline, addresses[0], config.TLSConfig)
		if err != nil {
			printError(fmt.Errorf("get leader failed: %w", err))
			return
		}
		fmt.Println(leader.String())
	case "cluster":
		cluster, err := __cluster(addresses, config)
		if err != nil {
			printError(fmt.Errorf("get cluster failed: %w", err))
			return
		}

		fmt.Printf("type: %v, version: %d, leader: %s\n", cluster.Type, cluster.Version, cluster.Leader.String())
		for _, m := range cluster.Machines {
			fmt.Printf("%s id: %d order: %d stability: %d version: %d available: %v\n",
				m.Addr.String(), m.ID, m.Order, m.Stability, m.Version, m.Available())
		}
	case "cluster-volatile":
		cluster, err := client.AdminCluster(deadline, addresses[0], config.TLSConfig)
		if err != nil {
			printError(fmt.Errorf("get cluster failed: %w", err))
			return
		}

		fmt.Printf("type: %v, version: %d\n", cluster.Type, cluster.Version)
		for _, m := range cluster.Machines {
			fmt.Printf("%s id: %d order: %d stability: %d version: %d available: %v\n",
				m.Addr.String(), m.ID, m.Order, m.Stability, m.Version, m.Available())
		}
	case "stat":
		c, err := client.NewStatsClient(addresses[0], config.Timeout, config.TLSConfig)
		if err != nil {
			printError(err)
			return
		}
		printStats([]*client.StatsClient{c})
	case "stats":
		cluster, err := __cluster(addresses, config)
		if err != nil {
			printError(fmt.Errorf("get cluster failed: %w", err))
			return
		}

		clients := make([]*client.StatsClient, len(cluster.Machines))
		for i, m := range cluster.Machines {
			clients[i], err = client.NewStatsClient(m.Addr.String(), config.Timeout, config.TLSConfig)
			if err != nil {
				printError(fmt.Errorf("new client: %s failed: %w", m.Addr.String(), err))
				return
			}
		}

		printStats(clients)
	case "tls-reinit":
		for _, address := range addresses {
			err := client.AdminTLSReinit(deadline, address, config.TLSConfig)
			if err != nil {
				printError(fmt.Errorf("tls-reinit %s failed: %w", address, err))
				return
			}
		}
		fmt.Println("Success!")
	case "warmup":
		for _, address := range addresses {
			err := warmup(deadline, address, config)
			if err != nil {
				printError(fmt.Errorf("warmup %s failed: %w", address, err))
				return
			}
		}
		fmt.Println("Success!")
	default:
		printError(fmt.Errorf("Unknown command: %s", args[0]))
	}
}
