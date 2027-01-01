# Found a security hole?

Tell it privately first, so that nobody can use it before there is a fix.

1. Open [**Report a vulnerability**](https://github.com/rthaines211/local-comic-server/security/advisories/new).
   You need a free GitHub account.
2. Say what someone could do with it, how you did it, and which version you have: it is
   on the status page, or in the Mac app under **LCS → About LCS**.
3. Send it. Only you and the maintainer can read it.

**Please don't** put it in an issue, a pull request or a post before it is fixed. If that
page doesn't open, make an [issue](https://github.com/rthaines211/local-comic-server/issues/new)
that says only "I found a security hole", without what it is, and you get a private place
for the rest.

LCS is made by one person, so an answer can take some days. Fixes go in the newest version
only. When it is out, the hole is described in the changelog, with your name if you like.

**What counts:** reading or changing a library without its password, reaching files
outside the comics folders, or a comic that takes over or crashes the server.

**Known, and not a hole:** at home LCS talks plain `http`, so someone on your network can
read along. [Remote access](docs/REMOTE-ACCESS.md) says how to use it safely from outside.
For holes in the Mac app or SpinRack, use
[their page](https://github.com/rthaines211/spinrack/security/advisories/new).
