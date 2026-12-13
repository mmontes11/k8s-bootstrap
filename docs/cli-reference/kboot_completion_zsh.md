## kboot completion zsh

Generate the autocompletion script for zsh

### Synopsis

Generate the autocompletion script for the zsh shell.

If shell completion is not already enabled in your environment you will need
to enable it.  You can execute the following once:

	echo "autoload -U compinit; compinit" >> ~/.zshrc

To load completions in your current shell session:

	source <(kboot completion zsh)

To load completions for every new session, execute once:

#### Linux:

	kboot completion zsh > "${fpath[1]}/_kboot"

#### macOS:

	kboot completion zsh > $(brew --prefix)/share/zsh/site-functions/_kboot

You will need to start a new shell for this setup to take effect.


```
kboot completion zsh [flags]
```

### Options

```
  -h, --help              help for zsh
      --no-descriptions   disable completion descriptions
```

### Options inherited from parent commands

```
      --dry-run            Generate the configuration files as usual without copying them to the target node or mutating the cluster
      --log-level string   Log level of the timestamped stdout logs: debug, info, warn or error (default "info")
```

### SEE ALSO

* [kboot completion](kboot_completion.md)	 - Generate the autocompletion script for the specified shell

