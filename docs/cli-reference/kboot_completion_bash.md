## kboot completion bash

Generate the autocompletion script for bash

### Synopsis

Generate the autocompletion script for the bash shell.

This script depends on the 'bash-completion' package.
If it is not installed already, you can install it via your OS's package manager.

To load completions in your current shell session:

	source <(kboot completion bash)

To load completions for every new session, execute once:

#### Linux:

	kboot completion bash > /etc/bash_completion.d/kboot

#### macOS:

	kboot completion bash > $(brew --prefix)/etc/bash_completion.d/kboot

You will need to start a new shell for this setup to take effect.


```
kboot completion bash
```

### Options

```
  -h, --help              help for bash
      --no-descriptions   disable completion descriptions
```

### Options inherited from parent commands

```
      --dry-run            Generate the configuration files as usual without copying them to the target node or mutating the cluster
      --log-level string   Log level of the timestamped stdout logs: debug, info, warn or error (default "info")
```

### SEE ALSO

* [kboot completion](kboot_completion.md)	 - Generate the autocompletion script for the specified shell

