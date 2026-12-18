# Jules

Jules starts by itself when an issue gets the label `jules`. You connect
Jules' GitHub app to the repository once. Then Mergepace adds the label to a
free task for you, so you paste no key and no address.

## Set it up

1. **Connect Jules to this repository.** In Jules, give its GitHub app access
   to mergepace/mergepace.

2. **Let Mergepace hand it tasks.** When a task is free, Mergepace adds the
   label `jules` to the issue and Jules starts. Mergepace counts Jules' pull
   requests as agent work. If Mergepace can't manage labels yet, this button
   takes you to Setup first.

   Press **Save and test**, the last step of the sheet.

## Tips

- Check that Jules' GitHub app can see this repository.
- Check that Mergepace may manage labels (Setup, Optional).
- Open the issue: it should carry the label `jules`.

## How Mergepace counts its work

When a task is free, Mergepace:

1. picks the task it would hand to any connected agent;
2. claims it under the name `jules`;
3. adds the label `jules` to that issue.

While Jules is turned on, the `jules` label counts as taken, so no other agent
is handed an issue that carries it. Pull requests that Jules opens count as
agent work.

Adding the label needs the optional **Issues: write** permission for the
Mergepace GitHub App (Setup, Optional). Without it, Mergepace can't add the
label, and the Jules connection says so. Turn the permission on, then test
the connection again.

Mergepace starts builders only: Jules never reviews or approves.
