// Package remotecopy copies files to remote nodes over SSH and SFTP.
//
// It connects to the node as root, verifying its host key against
// ~/.ssh/known_hosts and authenticating with the SSH agent or the default
// identity files — the same rules the ssh/scp calls of the former
// talos-config.sh script follow. The kboot join commands use it to push the
// configuration they generate to the node they configure.
package remotecopy

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

// dialTimeout bounds the TCP connection and the SSH handshake to the target
// node: a node that does not answer fails fast instead of hanging the command
// through the OS TCP retries.
const dialTimeout = 10 * time.Second

// Client is a connection to a remote node, used to upload files over SFTP.
type Client struct {
	sshClient  *ssh.Client
	sftpClient *sftp.Client
}

// Dial connects to targetNode as root over SSH and opens its SFTP subsystem.
func Dial(targetNode string) (*Client, error) {
	sshClient, err := dialSSH(targetNode)
	if err != nil {
		return nil, fmt.Errorf("connecting to %s: %w", targetNode, err)
	}

	sftpClient, err := sftp.NewClient(sshClient)
	if err != nil {
		_ = sshClient.Close()
		return nil, fmt.Errorf("opening SFTP connection to %s: %w", targetNode, err)
	}

	return &Client{sshClient: sshClient, sftpClient: sftpClient}, nil
}

// Close closes the connection to the node.
func (c *Client) Close() error {
	sftpErr := c.sftpClient.Close()
	sshErr := c.sshClient.Close()
	return errors.Join(sftpErr, sshErr)
}

// Upload copies a local file to the remote path over SFTP, creating the
// destination's parent directories and giving the file the same permissions
// scp would.
func (c *Client) Upload(local, remote string) error {
	source, err := os.Open(local)
	if err != nil {
		return fmt.Errorf("opening %s: %w", local, err)
	}
	defer func() { _ = source.Close() }()

	if parent := filepath.Dir(remote); parent != "" && parent != "." {
		if err := c.sftpClient.MkdirAll(parent); err != nil {
			return fmt.Errorf("creating %s: %w", parent, err)
		}
	}

	destination, err := c.sftpClient.OpenFile(remote, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return fmt.Errorf("uploading %s to %s: %w", local, remote, err)
	}

	if _, err := io.Copy(destination, source); err != nil {
		_ = destination.Close()
		return fmt.Errorf("uploading %s to %s: %w", local, remote, err)
	}
	if err := destination.Close(); err != nil {
		return fmt.Errorf("uploading %s to %s: %w", local, remote, err)
	}
	if err := c.sftpClient.Chmod(remote, 0o644); err != nil {
		return fmt.Errorf("uploading %s to %s: %w", local, remote, err)
	}
	return nil
}

// Read returns the content of the remote file.
func (c *Client) Read(remote string) ([]byte, error) {
	file, err := c.sftpClient.Open(remote)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", remote, err)
	}
	defer func() { _ = file.Close() }()

	content, err := io.ReadAll(file)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", remote, err)
	}
	return content, nil
}

// dialSSH connects to the target node as root, verifying its host key against
// ~/.ssh/known_hosts and authenticating with the SSH agent or the default
// identity files.
func dialSSH(targetNode string) (*ssh.Client, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	knownHosts, err := knownhosts.New(filepath.Join(home, ".ssh", "known_hosts"))
	if err != nil {
		return nil, fmt.Errorf("host key verification failed: %w (connect to the node once with ssh to record its host key)", err)
	}

	authMethods, cleanup, err := sshAuthMethods(home)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	address := net.JoinHostPort(targetNode, "22")
	conn, err := (&net.Dialer{Timeout: dialTimeout}).Dial("tcp", address)
	if err != nil {
		return nil, err
	}

	// The handshake gets the same budget as the connection; the deadline is
	// cleared afterwards so the SFTP session the connection carries runs
	// unbounded. NewClientConn closes conn itself when the handshake fails.
	_ = conn.SetDeadline(time.Now().Add(dialTimeout))
	sshConn, chans, reqs, err := ssh.NewClientConn(conn, address, &ssh.ClientConfig{
		User:            "root",
		HostKeyCallback: knownHosts,
		// Prefer the host key algorithms in the order OpenSSH does, so the
		// key OpenSSH recorded in known_hosts is the one verified.
		HostKeyAlgorithms: []string{
			ssh.KeyAlgoED25519,
			ssh.KeyAlgoECDSA256,
			ssh.KeyAlgoECDSA384,
			ssh.KeyAlgoECDSA521,
			ssh.KeyAlgoRSASHA256,
			ssh.KeyAlgoRSASHA512,
		},
		Auth: authMethods,
	})
	_ = conn.SetDeadline(time.Time{})
	if err != nil {
		return nil, err
	}
	return ssh.NewClient(sshConn, chans, reqs), nil
}

// sshAuthMethods collects the SSH public key signers: the ones offered by the
// SSH agent, plus the default identity files. cleanup releases the agent
// connection once authentication is done.
func sshAuthMethods(home string) (methods []ssh.AuthMethod, cleanup func(), err error) {
	cleanup = func() {}

	var signers []ssh.Signer

	if sshAuthSocket := os.Getenv("SSH_AUTH_SOCK"); sshAuthSocket != "" {
		agentConn, dialErr := net.Dial("unix", sshAuthSocket)
		if dialErr != nil {
			return nil, cleanup, dialErr
		}
		agentSigners, listErr := agent.NewClient(agentConn).Signers()
		if listErr != nil {
			_ = agentConn.Close()
			return nil, cleanup, listErr
		}
		signers = append(signers, agentSigners...)
		cleanup = func() { _ = agentConn.Close() }
	}

	for _, name := range []string{"id_rsa", "id_ed25519", "id_ecdsa"} {
		key, readErr := os.ReadFile(filepath.Join(home, ".ssh", name))
		if readErr != nil {
			continue
		}
		signer, parseErr := ssh.ParsePrivateKey(key)
		if parseErr != nil {
			continue
		}
		signers = append(signers, signer)
	}

	if len(signers) == 0 {
		return nil, cleanup, errors.New("no SSH credentials found: load a key into the SSH agent or add ~/.ssh/id_rsa, id_ed25519 or id_ecdsa")
	}

	return []ssh.AuthMethod{ssh.PublicKeys(signers...)}, cleanup, nil
}
