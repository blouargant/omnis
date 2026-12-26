# Passwords

An agent can run a command that needs a password **without ever seeing the
password**. omnis asks you for it in a masked field, gives it to the command
itself, and hides it from the output the agent reads.

## In a chat

Ask for what you need: *"back up the photos to the NAS with scp"*, *"restart
nginx, it needs sudo"*. The agent uses its `run_with_secret` tool and you get two
cards:

1. **Password needed** shows the exact command. Type the password.
2. **Save the password?** Choose *Use once* to forget it, or *Save for this
   command*.

Never type a password in the chat itself: the agent would read it.

## Saved passwords

Saved passwords go to a vault encrypted under a passphrase you choose the first
time (at least 12 characters). The passphrase is stored nowhere. If you forget
it, the saved passwords are lost.

A saved password works only for the **exact commands you approved**, in the same
folder. For any other command, omnis shows the command and asks for the
passphrase again. Changing a script the command runs also cancels the approval.

## Scheduled tasks

A [scheduled task](18-commands.md) can use a saved password with nobody present:

1. Run the command once in a chat and choose **Save for this command**.
2. Create the schedule, and name the same command, folder and password in its
   prompt.
3. A restart of omnis locks the vault. The next task that needs a password
   **waits up to an hour**, and omnis asks for your passphrase in a window over the
   chat, in every open browser. If none is open, it asks the next time you open
   omnis. After an hour the task gives up and reports it did not run.

You do not have to wait for that. When omnis starts, it checks which scheduled
tasks use a saved password: those that asked for one in an earlier run, and new
ones whose prompt gives the password's name. If there are any, a card at
the top right of the page names the next one and its time, with an **Unlock** button.

You can also unlock the vault ahead of time from the account menu (**Unlock
passwords**) or with `/unlock`.

## Settings → Passwords

The page lists the saved passwords and the commands each may be sent to. You can
unlock or lock the vault, withdraw a command, or delete a password. It never
shows a password.

## How it is sent

| `via` | What happens |
|---|---|
| `prompt` (default) | Answers the program's own prompt (`sudo`, `ssh`, `scp`, `psql`…), and only once the program has stopped displaying what is typed. A second prompt means the password was refused: omnis stops there. |
| `stdin` | Writes the password to standard input, alone or inside a text, for example a `curl -K -` configuration. |

The password is never put in an argument or an environment variable, where other
programs could read it. [Permission rules](13-permissions.md) that deny a `Bash`
command and [hooks](22-hooks.md) on `Bash` apply here too.

## Limits

- **You approve the command, so read it.** omnis hides the password from the
  output, including in base64, hexadecimal and URL form, but a command written to
  leak it another way could succeed.
- The agent's shell runs under the same system account as omnis. The vault file
  is useless without your passphrase, but a hostile program on that account could
  still attack a command while it runs.
- After an approved `ssh` or `sudo`, the remote side or the program decides what
  happens. Approve only hosts and scripts you trust.
- Not available on Windows.

An agent has this tool when its **Password entry** tool group is on (Settings →
Agents & squads → an agent → Tools). It is on for the System squad's leader and
its Linux administrator.
