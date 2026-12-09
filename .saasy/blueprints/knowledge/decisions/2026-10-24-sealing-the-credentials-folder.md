---
status: intact
layer: framework
keeps-guarantee: yes
---

# How the credentials folder is sealed, locked, and cleared of saasy's own leftovers

*Status: intact.*

**Decision:**

1. The folder's key is a random `age` key of the hybrid post-quantum kind, kept in one file sealed under the passphrase by `age`'s scrypt at `age`'s own work factor, about a second (`credentials.WorkFactor`), with its public half beside it in plain. Every secret is sealed to the public half, so sealing a file needs it alone and a read needs the key.
2. One lock covers the whole folder, a plain file at its top: a turn of encryption on or off holds it alone, and everything else that reads or writes the folder shares it, `saasy serve` for as long as it runs (`Folder.Alone`, `Folder.Share`).
3. The passphrase prompt restores the terminal's settings before it acts on a signal that stops it, dropping what was typed and not read each time; a suspend stops the process as its own default would, and the prompt asks afresh once the process is continued (`internal/passphrase`).
4. Each turn first clears saasy's own leftovers: the staged files a turn or a write cut short left, under saasy's own temporary names, in `secrets/` and at the folder's top, each removal said in a line; nothing else in the folder is mended (`Folder.clearLeftovers`).

**Why:**

- The key's shape is `age`'s own guidance: its passphrase recipient is not recommended for automated systems, and its pattern for many files under one passphrase is a native key in a passphrase-sealed file, the files sealed to its public half. restic, Borg, gocryptfs, and Vault each wrap a stored key the same way. So the one-second derivation is paid once per unlock, not once per file, and a write asks nothing.
- One check for a running daemon at a turn's start could be outrun by a write or by a second turn: a decrypt stranding a file sealed beside it, two encrypts stranding files sealed to the key the other replaced.
- A restore that keeps what was typed hands a half-typed passphrase to the shell when another process ends the prompt.
- A staged file is saasy's own, made and named under the lock, and nothing else reads it, so clearing it is not mending the user's folder; a turn that passed over a file already as it wanted it had left the plain copy a decrypt cut short had staged.

**Rejected:**

- Every file sealed to the passphrase itself: a one-second, 256 MiB derivation on every read and write, the daemon holding the passphrase to write a file back, every write asking, and a passphrase change rewriting every file.
- Decrypt listing the secrets again before it removes the key, in place of the one lock: it narrows the window and leaves two encrypts open.
- The public half kept only inside the sealed file: it closes the swap of a sealed file, at the cost of every write asking.
- The start refusing a leftover, as it refuses an abandoned working folder.
