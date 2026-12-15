/*
	Copyright NetFoundry Inc.

	Licensed under the Apache License, Version 2.0 (the "License");
	you may not use this file except in compliance with the License.
	You may obtain a copy of the License at

	https://www.apache.org/licenses/LICENSE-2.0

	Unless required by applicable law or agreed to in writing, software
	distributed under the License is distributed on an "AS IS" BASIS,
	WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
	See the License for the specific language governing permissions and
	limitations under the License.
*/

package tunnel

import (
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/openziti/sdk-golang/v2/ziti/sdkinfo"
	"github.com/openziti/ziti/v2/common/logging"
	"github.com/openziti/ziti/v2/ziti/cmd/common"
	"github.com/openziti/ziti/v2/ziti/util"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/channel/v5"
	"github.com/openziti/sdk-golang/v2/ziti"
	"github.com/openziti/ziti/v2/common/agent"
	"github.com/openziti/ziti/v2/common/agentlog"
	"github.com/openziti/ziti/v2/common/version"
	"github.com/openziti/ziti/v2/tunnel"
	"github.com/openziti/ziti/v2/tunnel/dns"
	"github.com/openziti/ziti/v2/tunnel/entities"
	"github.com/openziti/ziti/v2/tunnel/intercept"
	"github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
)

const (
	svcPollRateFlag     = "svcPollRate"
	resolverCfgFlag     = "resolver"
	dnsSvcIpRangeFlag   = "dnsSvcIpRange"
	dnsUpstreamFlag     = "dnsUpstream"
	dnsUpstreamModeFlag = "dnsUpstreamMode"
	dnsUnanswerableFlag = "dnsUnanswerable"
	dnsHostsFileFlag    = "dnsHostsFile"
	dnsExcludeFlag      = "dnsExclude"
)

var hostSpecificCmds []func() *cobra.Command

func NewTunnelCmd(legacy bool) *cobra.Command {
	var root = &cobra.Command{
		Use:              "tunnel",
		Short:            "Ziti Tunnel",
		PersistentPreRun: rootPreRun,
		Hidden:           true,
	}

	root.PersistentFlags().BoolP("verbose", "v", false, "Enable verbose mode")
	root.PersistentFlags().StringP("identity", "i", "", "Path to JSON file that contains an enrolled identity")
	root.PersistentFlags().String("identity-dir", "", "Path to directory file that contains one or more enrolled identities")
	root.PersistentFlags().Uint(svcPollRateFlag, 15, "Set poll rate for service updates (seconds). Polling in proxy mode is disabled unless this value is explicitly set")
	root.PersistentFlags().StringP(resolverCfgFlag, "r", "udp://127.0.0.1:53", "Resolver configuration")
	root.PersistentFlags().StringSlice(dnsUpstreamFlag, nil, "Upstream DNS server(s) for recursive queries (e.g., udp://10.96.0.10:53 or tcp://8.8.8.8:53). Repeat or comma-separate to specify multiple. See --dnsUpstreamMode for how multiple upstreams are queried.")
	root.PersistentFlags().String(dnsUpstreamModeFlag, "", "How multiple DNS upstreams are queried (parallel|serial|failover|random, default: parallel). parallel fans out to all at once; serial/failover/random query one at a time and fail through to the next.")
	root.PersistentFlags().String(dnsUnanswerableFlag, "", "Disposition for unanswerable DNS queries (timeout|servfail|refused, default: refused)")
	root.PersistentFlags().String(dnsHostsFileFlag, "", "hosts-format file (e.g. /etc/hosts) whose names are answered before ziti intercepts are considered; re-read when it changes")
	root.PersistentFlags().StringSlice(dnsExcludeFlag, nil, "names (or *.suffix wildcards) that must never resolve to a ziti address; they are forwarded to --dnsUpstream instead")
	root.PersistentFlags().StringVar(&logFormatter, "log-formatter", "", "Specify log formatter [json|pretty|text]; default is pretty on a terminal and json when redirected (ZITI_LOG_NO_JSON forces pretty)")
	root.PersistentFlags().StringP(dnsSvcIpRangeFlag, "d", "100.64.0.1/10", "cidr to use when assigning IPs to unresolvable intercept hostnames")
	root.PersistentFlags().BoolVar(&cliAgentEnabled, "cli-agent", true, "Enable/disable CLI Agent (enabled by default)")
	root.PersistentFlags().StringVar(&cliAgentAddr, "cli-agent-addr", "", "Specify where CLI Agent should listen (ex: unix:/tmp/myfile.sock or tcp:127.0.0.1:10001)")
	root.PersistentFlags().StringVar(&cliAgentAlias, "cli-agent-alias", "", "Alias which can be used by ziti agent commands to find this instance")
	root.PersistentFlags().BoolVar(&sdkFlowControl, "sdk-flow-control", true, "enables sdk flow control")
	root.PersistentFlags().Uint8Var(&maxDefaultConnections, "default-connections", 2, "sets the desired number of default connections")
	root.PersistentFlags().Uint8Var(&maxControlConnections, "control-connections", 1, "sets the desired number of control connections")
	logging.AddFlags(root.PersistentFlags())
	root.AddCommand(NewHostCmd())
	root.AddCommand(NewProxyCmd())
	for _, cmdF := range hostSpecificCmds {
		cmd := cmdF()
		if cmd.Name() != "run" || legacy { // only include run in 'ziti tunnel' tree
			root.AddCommand(cmdF())
		}
	}

	versionCmd := common.NewVersionCmd()
	versionCmd.Hidden = true
	versionCmd.Deprecated = "use 'ziti version' instead of 'ziti router version'"
	root.AddCommand(versionCmd)

	return root
}

var interceptor intercept.Interceptor
var logFormatter string
var cliAgentEnabled bool
var cliAgentAddr string
var cliAgentAlias string
var sdkFlowControl bool
var maxDefaultConnections uint8
var maxControlConnections uint8

func rootPreRun(cmd *cobra.Command, _ []string) {
	verbose, err := cmd.Flags().GetBool("verbose")
	if err != nil {
		println("err")
	}
	asyncOpts, err := logging.OptionsFromFlags(cmd.Flags())
	if err != nil {
		logrus.WithError(err).Fatal("invalid --log-* flags")
	}
	format := logging.ResolveFormat(logFormatter, os.Stderr)
	handler, err := logging.BuildHandlerForFormat(os.Stderr, asyncOpts, format)
	if err != nil {
		logrus.WithError(err).Fatal("unable to build log handler")
	}
	initialLevel := slog.LevelInfo
	if verbose {
		initialLevel = slog.LevelDebug
	}
	logging.Install(handler, initialLevel)

	// Route channel's lifecycle logging through the slog registry, named by
	// the channel's logical name, so the channel type is visible in output and
	// operators can tune verbosity per channel type independently of the
	// global level.
	channel.SetLoggerFor(logging.For)

	util.LogReleaseVersionCheck()

	// Must happen before the subcommand's RunE/Run (e.g. tproxy's interceptor
	// construction), which reads the DNS intercept IP range to install the
	// local route on lo.
	dnsIpRange, _ := cmd.Flags().GetString(dnsSvcIpRangeFlag)
	if err := intercept.SetDnsInterceptIpRange(dnsIpRange); err != nil {
		logrus.Fatalf("invalid dns service IP range %s: %v", dnsIpRange, err)
	}
}

func rootPostRun(cmd *cobra.Command, _ []string) {
	log := pfxlog.Logger()

	if cliAgentEnabled {
		// don't use the agent's shutdown handler. it calls os.Exit on SIGINT
		// which interferes with the servicePoller shutdown
		cleanup := false
		if err := agent.RegisterLogLevelHandlers(agentlog.DefaultLogLevelCallbacks()); err != nil {
			log.WithError(err).Error("failed to register agent log-level handlers")
		}
		err := agent.Listen(agent.Options{
			Addr:            cliAgentAddr,
			ShutdownCleanup: &cleanup,
			AppAlias:        cliAgentAlias,
			AppType:         "tunnel",
			CustomOps: map[byte]func(c net.Conn) error{
				AgentDump:           handleAgentDump,
				agent.CustomOpAsync: HandleAgentAsyncOp,
			},
		})

		if err != nil {
			log.WithError(err).Error("failed to start CLI agent")
		}
	}

	sdkinfo.SetApplication("ziti-tunnel", version.GetVersion())

	resolverConfig := cmd.Flag(resolverCfgFlag).Value.String()
	upstreams, _ := cmd.Flags().GetStringSlice(dnsUpstreamFlag)
	upstreamMode, _ := cmd.Flags().GetString(dnsUpstreamModeFlag)
	unansweredDisposition, _ := cmd.Flags().GetString(dnsUnanswerableFlag)
	hostsFile, _ := cmd.Flags().GetString(dnsHostsFileFlag)
	excludes, _ := cmd.Flags().GetStringSlice(dnsExcludeFlag)
	resolver, err := dns.NewResolver([]string{resolverConfig}, upstreams, unansweredDisposition, upstreamMode,
		dns.LocalOverrideConfig{HostsFile: hostsFile, Exclude: excludes})
	if err != nil {
		log.WithError(err).Fatal("failed to start DNS resolver")
	}

	serviceListenerGroup := intercept.NewServiceListenerGroup(interceptor, resolver)

	if idDir := cmd.Flag("identity-dir").Value.String(); idDir != "" {
		files, err := os.ReadDir(idDir)
		if err != nil {
			log.Fatalf("failed to scan directory %s: %v", idDir, err)
		}

		for _, file := range files {
			if filepath.Ext(file.Name()) == ".json" {
				fn, err := filepath.Abs(filepath.Join(idDir, file.Name()))
				if err != nil {
					log.Fatalf("failed to listing file %s: %v", file.Name(), err)
				}
				go startIdentity(cmd, serviceListenerGroup, fn)
			}
		}
	} else {
		identityJson := cmd.Flag("identity").Value.String()
		startIdentity(cmd, serviceListenerGroup, identityJson)
	}

	serviceListenerGroup.WaitForShutdown()

	if cliAgentEnabled {
		agent.Close()
	}
}

func startIdentity(cmd *cobra.Command, serviceListenerGroup *intercept.ServiceListenerGroup, identityJson string) {
	log := pfxlog.Logger()

	log.Infof("loading identity: %v", identityJson)
	zitiCfg, err := ziti.NewConfigFromFile(identityJson)
	if err != nil {
		log.Fatalf("failed to load ziti configuration from %s: %v", identityJson, err)
	}

	zitiCfg.ConfigTypes = []string{
		entities.ClientConfigV1,
		entities.ServerConfigV1,
		entities.InterceptV1,
		entities.HostConfigV1,
		entities.HostConfigV2,
		entities.ProxyV1,
	}

	zitiCfg.MaxControlConnections = uint32(maxControlConnections)
	zitiCfg.MaxDefaultConnections = uint32(maxDefaultConnections)

	serviceListener := serviceListenerGroup.NewServiceListener()
	svcPollRate, _ := cmd.Flags().GetUint(svcPollRateFlag)
	options := &ziti.Options{
		RefreshInterval: time.Duration(svcPollRate) * time.Second,
		OnContextReady: func(ctx ziti.Context) {
			serviceListener.HandleProviderReady(tunnel.NewContextProvider(ctx))
		},
		OnServiceUpdate: serviceListener.HandleServicesChange,
		EdgeRouterUrlFilter: func(url string) bool {
			return strings.HasPrefix(url, "tls:")
		},
	}

	rootPrivateContext, err := ziti.NewContextWithOpts(zitiCfg, options)

	if err != nil {
		pfxlog.Logger().WithError(err).Fatal("could not create ziti sdk context")
	}

	RegisterContext(identityJson, rootPrivateContext)

	for {
		if err = rootPrivateContext.Authenticate(); err != nil {
			log.WithError(err).Error("failed to authenticate")
			time.Sleep(30 * time.Second)
		} else {
			return
		}
	}
}
