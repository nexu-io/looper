package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
	"restate-looper/internal/loop"
	"restate-looper/internal/review"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}

	subcmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch subcmd {
	case "setup-app":
		err = runSetupApp(args)
	case "serve":
		err = runServe(args)
	case "-h", "--help", "help":
		printUsage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q\n\n", subcmd)
		printUsage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Fprintf(os.Stderr, `restate-looper — looks after GitHub repositories with codex app-server

Usage:
  restate-looper setup-app --webhook-url https://looper.example.com   Create the GitHub App
  restate-looper serve --repos nexu-io/looper                         Look after repositories

Add -h to either for all flags.
`)
}

// --- serve subcommand ---

func runServe(args []string) (err error) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	repos := fs.String("repos", "nexu-io/looper", "Comma-separated owner/repo list to handle, or owner/repo:branch for only the pull requests into that branch; other events are ignored")
	pollEvery := fs.Duration("poll-deliveries", 5*time.Second, "How often to read new events from GitHub")
	appCreds := fs.String("app-creds", ghclient.DefaultAppPath(), "The GitHub App's credentials, as setup-app saved them")
	workDir := fs.String("work-dir", ".restate-looper", "Folder for the ledger, the goals and checkouts")
	policiesDir := fs.String("policies-dir", "policies", "Folder with the policies")
	shadow := fs.Bool("shadow", true, "Kept for older start commands; there is no other mode")
	actIn := fs.String("act-in", "", "Comma-separated owner/repo where Looper may make every request in internal/github/rules.go; elsewhere it only reads")
	commentIn := fs.String("comment-in", "", "Comma-separated owner/repo where Looper may only comment, also as a review that neither approves nor requests changes")
	approveInto := fs.String("approve-into", "", "Comma-separated owner/repo:branch of repositories in --act-in or --comment-in where Looper may approve pull requests; people merge them")
	mergeInto := fs.String("merge-into", "", "Comma-separated owner/repo:branch where Looper may approve and merge pull requests, through the merge queue only")
	peopleDecide := fs.String("people-decide", "", "Comma-separated owner/repo:path of files or folders; a pull request that changes one is merged only after a person agrees")
	runIn := fs.String("run-in", "", "owner/repo whose branch run-code has the workflow that runs the code of pull requests for reviews, in public; without it reviews only read")
	fixInto := fs.String("fix-into", "", "Comma-separated owner/repo:branch where Looper may have fixes for issues written; needs --run-in")
	fixAs := fs.String("fix-as", "", "Credentials of a second GitHub App that opens the pull requests with fixes; without it none are opened, but drafts still go to --run-in, whose logs may be public")
	reservedLabels := fs.String("reserved-labels", "", "Comma-separated label prefixes Looper must not touch, e.g. ones that start other automation")
	tell := fs.String("tell-lark", "", "Feishu open_id of the person who runs Looper")
	sentry := fs.String("sentry", "", "Read production errors for owner/repo=org/projectID/environment/releasePrefix")
	token := fs.String("sentry-token", "", "File with a read-only Sentry token")
	model := fs.String("model", "", "Optional Codex model override")
	codexBin := fs.String("codex-bin", codexrpc.DefaultCodexBinary(), "Path to codex binary")
	callsPerHour := fs.Int("calls-per-hour", 2000, "Model calls allowed per hour for all repositories together; a review or a fix counts three times")

	atOnce := fs.Int("at-once", 40, "Judgments and reviews that may run at the same time; the model service refuses too many")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if !*shadow {
		return errors.New("--shadow=false is gone: name the repositories Looper may change with --act-in")
	}
	if *pollEvery <= 0 {
		return errors.New("--poll-deliveries must be more than 0")
	}
	if *atOnce < 1 {
		return errors.New("--at-once must be at least 1")
	}
	if *callsPerHour < 3 {
		return errors.New("--calls-per-hour must be at least 3, the cost of one review")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	facts, err := ledger.Open(filepath.Join(*workDir, "ledger"))
	if err != nil {
		return err
	}
	ch := &channel{ledger: facts, repos: map[string]string{}, runIn: strings.ToLower(*runIn)}
	for _, slug := range strings.Split(*repos, ",") {
		slug, base, scoped := strings.Cut(strings.TrimSpace(slug), ":")
		slug = strings.ToLower(slug)
		if _, twice := ch.repos[slug]; twice || scoped && base == "" {
			return fmt.Errorf("--repos: %q is there twice or names no branch", slug)
		}
		ch.repos[slug] = base
	}
	defer func() {
		if err != nil && ctx.Err() == nil {
			ch.report(fmt.Errorf("could not start: %w", err))
		}
	}()
	if err := ch.watchForCrash(filepath.Join(*workDir, "crash")); err != nil {
		return err
	}

	var production *sentryProject
	if *sentry != "" {
		production, err = parseSentry(*sentry, *token, *tell, ch.repos)
		if err != nil {
			return err
		}
	}

	var people []string
	for _, target := range strings.Split(*peopleDecide, ",") {
		slug, path, _ := strings.Cut(strings.TrimSpace(target), ":")
		if _, ok := ch.repos[strings.ToLower(slug)]; ok && filepath.IsLocal(path) {
			people = append(people, target)
		} else if target != "" {
			return fmt.Errorf("--people-decide %q must be owner/repo:path of a repository in --repos, with a path inside it", target)
		}
	}
	app, err := ghclient.LoadApp(*appCreds)
	if err != nil {
		return err
	}
	client, err := ghclient.NewClient(ghclient.ClientConfig{
		App: app, Bases: ch.repos, ActIn: strings.Split(*actIn, ","), CommentIn: strings.Split(*commentIn, ","), ApproveInto: strings.Split(*approveInto, ","), MergeInto: strings.Split(*mergeInto, ","), ReservedLabels: strings.Split(*reservedLabels, ","), RunIn: *runIn,
	})
	if err != nil {
		return err
	}
	fixIn := map[string]string{}
	for _, target := range strings.Split(*fixInto, ",") {
		if slug, branch, ok := strings.Cut(strings.TrimSpace(target), ":"); ok && branch != "" && client.CanAct(slug) && !client.OnlyComments(slug) && *runIn != "" {
			fixIn[strings.ToLower(slug)] = branch
		} else if target != "" {
			return fmt.Errorf("--fix-into %q must be owner/repo:branch of a repository in --act-in, and needs --run-in", target)
		}
	}
	var fixer *ghclient.Fixer
	if *fixAs != "" {
		other, err := ghclient.LoadApp(*fixAs)
		if err != nil {
			return err
		}
		if other.ID == app.ID {
			return errors.New("--fix-as must be another App: nobody can approve their own pull request")
		}
		if fixer, err = ghclient.NewFixer(other, "", fixIn); err != nil {
			return err
		}
	}
	folder, err := filepath.Abs(*workDir)
	if err != nil {
		return err
	}
	_ = os.RemoveAll(filepath.Join(folder, "worktrees")) // what a crash left behind
	codex, err := codexrpc.Start(ctx, *codexBin)
	if err != nil {
		return fmt.Errorf("start codex app-server: %w", err)
	}
	defer codex.Close()

	ch.self = client.Login()
	ch.base = func(repo string, number int) (string, error) {
		base, err := client.PullBase(ctx, repo, number)
		if ghclient.Final(err) { // asking again would hold up every other event
			err = fmt.Errorf("%w: %w", errBadEvent, err)
		}
		return base, err
	}
	ch.pushed = func(repo, ref, sha, by string) error {
		err := final(client.Queued(ctx, repo, ref, sha, by))
		if errors.Is(err, loop.ErrFinal) {
			return fmt.Errorf("%w: %w", errBadEvent, err)
		}
		return err
	}
	ch.why = func(repo string, check int64) (string, error) {
		why, err := client.WhyFailed(ctx, repo, check)
		if ghclient.Final(err) { // the failure itself still counts
			return "", nil
		}
		return why, err
	}
	policies, err := reviewPolicies(*policiesDir)
	if err != nil {
		return err
	}
	l := newLoop(ch, client, codex, facts, *policiesDir, *model, folder, *runIn != "", fixIn, fixer, people)
	l.Report = ch.report
	if *tell != "" {
		l.Tell = tellLark(*tell)
	}
	l.CallsPerHour, l.AtOnce = *callsPerHour, *atOnce
	repoIDs := map[int64]bool{}
	for slug := range ch.repos {
		owner, repo, _ := strings.Cut(slug, "/")
		if owner == "" || repo == "" || strings.Contains(repo, "/") {
			return fmt.Errorf("--repos: %q is not owner/repo", slug)
		}
		id, err := client.RepositoryID(ctx, owner, repo)
		if err != nil {
			return err
		}
		repoIDs[id], l.Repos = true, append(l.Repos, slug)
	}
	// From here on every delivery is kept until it is read, so nothing falls in between.
	puller, err := newDeliveryPuller(client, ch, repoIDs, filepath.Join(*workDir, "delivery-cursor"), time.Now())
	if err != nil {
		return err
	}
	// What happened before this is history the first time it is read; the rest is news.
	boundary := time.Now().Truncate(time.Second) // as precise as GitHub's times
	if puller.cursor.Before(boundary.Add(deliveryOverlap)) {
		boundary = puller.cursor.Add(-deliveryOverlap).Truncate(time.Second)
	}
	// Events go on where they stopped, so a restart alone is no reason to read everything again.
	catchUp := func() (err error) {
		for _, slug := range l.Repos {
			last, _, failed := ch.caughtUpAt(slug)
			if failed == nil && time.Since(last) >= catchUpEvery {
				failed = ch.CatchUp(ctx, client, slug, boundary)
			}
			err = errors.Join(err, failed)
		}
		return err
	}
	if err := catchUp(); err != nil {
		return err
	}
	ch.wake = l.Wake
	if err := l.Start(ctx); err != nil {
		return err
	}
	defer l.Wait()
	defer stop()
	fmt.Printf("[serve] looking after %s as %s, reading events every %s, policy %s\n", strings.Join(l.Repos, ", "), app, *pollEvery, policies[0].Hash)
	go func() {
		for tick := time.NewTicker(time.Hour); ; {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if err := catchUp(); err != nil && ctx.Err() == nil {
					ch.report(fmt.Errorf("daily catch-up, will retry in an hour: %w", err))
				}
				if err := l.Reviews.(*review.Reviews).TakeBack(ctx, l.Repos); err != nil && ctx.Err() == nil {
					ch.report(fmt.Errorf("take back a policy, will retry in an hour: %w", err))
				}
			}
		}
	}()
	if production != nil {
		go production.watch(ctx, ch)
	}
	go puller.Run(ctx, *pollEvery)
	select {
	case <-codex.Gone():
		err := errors.New("codex ended by itself")
		ch.report(err)
		return err // whoever keeps Looper running starts both again
	case <-ctx.Done():
	}
	fmt.Println("\n[serve] shutting down cleanly...")
	return nil
}

func tellLark(owner string) func(context.Context, string, string) error {
	return func(ctx context.Context, key, text string) error {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "lark-cli", "im", "+messages-send", "--as", "bot", "--user-id", owner, "--text", "-", "--idempotency-key", key)
		cmd.Stdin = strings.NewReader(text) // arguments can be read by others on the machine
		return cmd.Run()
	}
}

// elsewhere is what a policy's file "plugins", one name a line, calls review.Elsewhere. Code that changes
// what it tells a review gets a new name, and with it the policy a new hash.
const elsewhere = "elsewhere-1"

// reviewPolicies reads the policy that reviews go by, and those on trial beside it: the file "trials"
// in the same folder has a line "<folder> <percent>" for each.
func reviewPolicies(dir string) ([]review.Policy, error) {
	all := []review.Policy{{Dir: dir}}
	table, err := os.ReadFile(filepath.Join(dir, "trials"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	total := 0
	for line := range strings.Lines(string(table)) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		share := -1
		if len(fields) == 2 {
			if n, err := strconv.Atoi(fields[1]); err == nil {
				share = n
			}
		}
		if share < 0 || share > 100-total {
			return nil, fmt.Errorf("trials: %q is not a folder and its percent, or all are more than 100", strings.TrimSpace(line))
		}
		total += share
		all = append(all, review.Policy{Dir: filepath.Join(dir, fields[0]), Share: share})
	}
	for i := range all {
		if all[i].Hash, err = policyHash(all[i].Dir); err != nil {
			return nil, err
		}
		names, err := os.ReadFile(filepath.Join(all[i].Dir, "plugins"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		for _, name := range strings.Fields(string(names)) {
			if name != elsewhere || slices.Contains(all[i].Plugins, name) {
				return nil, fmt.Errorf("plugins: %q is unknown or named twice", name)
			}
			all[i].Plugins = append(all[i].Plugins, name)
		}
		if i == 0 {
			continue
		}
		if _, err := os.Stat(filepath.Join(all[i].Dir, "run.md")); err != nil { // before it costs a review
			return nil, err
		}
		if slices.ContainsFunc(all[1:i], func(p review.Policy) bool { return p.Hash == all[i].Hash }) {
			return nil, fmt.Errorf("trials: %s is the same policy as another line", all[i].Dir)
		}
	}
	return all, nil
}

func policyHash(dir string) (string, error) {
	h := sha256.New()
	for _, name := range []string{"charter.md", "review.md", "settle.md", "run.md", "plugins"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if (name == "run.md" || name == "plugins") && errors.Is(err, os.ErrNotExist) { // run.md is only needed with --run-in
			continue
		}
		if err != nil {
			return "", err
		}
		_, _ = h.Write([]byte(name + "\n"))
		_, _ = h.Write(data)
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}
