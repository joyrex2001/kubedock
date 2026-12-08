package cmd

import (
	"bufio"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/joyrex2001/kubedock/internal/copyhelper"
)

var copyHelperCmd = &cobra.Command{
	Use:   "copy-helper",
	Short: "Helper that runs inside containers to copy files to and from them (used with --enable-copy-helper)",
	Long: "Helper that runs inside containers to copy files to and from them. Kubedock installs it in every " +
		"container when started with --enable-copy-helper, so copying files works for images without tar or a shell.",
}

var copyHelperInstallCmd = &cobra.Command{
	Use:   "install <destination>",
	Short: "Install the kubedock binary at the given location",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return copyhelper.Install(args[0])
	},
}

var copyHelperArchiveCmd = &cobra.Command{
	Use:   "archive <directory> <name>",
	Short: "Write a tar archive of name, relative to directory, to stdout",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		w := bufio.NewWriterSize(os.Stdout, 64*1024)
		if err := copyhelper.Archive(w, args[0], args[1]); err != nil {
			return err
		}
		return w.Flush()
	},
}

var copyHelperExtractCmd = &cobra.Command{
	Use:   "extract <directory>",
	Short: "Extract a tar archive read from stdin into directory (compression is detected automatically)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return copyhelper.Extract(bufio.NewReaderSize(os.Stdin, 64*1024), args[0])
	},
}

var copyHelperStatCmd = &cobra.Command{
	Use:   "stat <path>",
	Short: "Print whether path is a folder, a file, or missing",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		fmt.Println(copyhelper.Stat(args[0]))
	},
}

func init() {
	rootCmd.AddCommand(copyHelperCmd)
	copyHelperCmd.AddCommand(copyHelperInstallCmd, copyHelperArchiveCmd, copyHelperExtractCmd, copyHelperStatCmd)
	for _, c := range copyHelperCmd.Commands() {
		// report errors on stderr only, as stdout may carry the archive,
		// and usage output would only add noise to the copy request error.
		c.SilenceUsage = true
		c.SilenceErrors = true
		if run := c.RunE; run != nil {
			c.RunE = func(cmd *cobra.Command, args []string) error {
				if err := run(cmd, args); err != nil {
					fmt.Fprintf(os.Stderr, "copy-helper %s: %s\n", cmd.Name(), err)
					os.Exit(1)
				}
				return nil
			}
		}
	}
}
