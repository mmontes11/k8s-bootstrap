## kboot completion fish

Generate the autocompletion script for fish

### Synopsis

Generate the autocompletion script for the fish shell.

To load completions in your current shell session:

	kboot completion fish | source

To load completions for every new session, execute once:

	kboot completion fish > ~/.config/fish/completions/kboot.fish

You will need to start a new shell for this setup to take effect.


```
kboot completion fish [flags]
```

### Options

```
  -h, --help              help for fish
      --no-descriptions   disable completion descriptions
```

### Options inherited from parent commands

```
      --dry-run            Generate the configuration files as usual without copying them to the target node or mutating the cluster
      --log-level string   Log level of the timestamped stdout logs: debug, info, warn or error (default "info")
```

### SEE ALSO

* [kboot completion](kboot_completion.md)	 - Generate the autocompletion script for the specified shell

