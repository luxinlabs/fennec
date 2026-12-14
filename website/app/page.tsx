import type { CSSProperties, ReactNode } from 'react';
import { ArrowRight, ArrowUpRight, Download, Github, Check, Smartphone } from 'lucide-react';
import WorkflowArchitecture from '../components/WorkflowArchitecture';
import MagpieArchitecture from '../components/MagpieArchitecture';
import PermissionShowcase from '../components/PermissionShowcase';
import Demo from '../components/Demo';
import MobileShowcase from '../components/MobileShowcase';
import MotionEffects from '../components/MotionEffects';
import Comparison from '../components/Comparison';
import WorkerShowcase from '../components/WorkerShowcase';
import TextGenerate from '../components/TextGenerate';
import HeroGlow from '../components/HeroGlow';
import { agents } from '../components/agents';
import { SiteHeader, SiteFooter, repo, appStore } from '../components/SiteChrome';
import './landing.css';

const download = '/download/fennec/latest';
// The Fennec vs Cursor vs Codex comparison (components/Comparison.tsx) is
// hidden for now; set this to true to show it again.
const showComparison = false;
// The "Any agent. Any provider." Magpie routing section
// (components/MagpieArchitecture.tsx) is hidden too.
const showRouting = false;
// Every Download button reads the same as the header's, with the Apple
// Silicon requirement in small type underneath.
function Start() {
  return <span className="download-stack"><a className="button primary download-button" href={download}><Download size={17}/>Download for Mac</a><small className="download-hint">Apple Silicon</small></span>;
}

export default function Home() {
  return <>
    <MotionEffects/>
    <SiteHeader cta={{ label: 'Download for Mac', short: 'Download', href: download }}/>
    <main className="fennec-landing">
      <HeroGlow/>
      <section className="hero">
        <h1><TextGenerate text="An always-on home for your agents." step={90}/></h1>
        <p><TextGenerate text="Run Claude Code, Codex, Pi, and more all together, in our cloud or on hardware you own." delay={450} step={22}/> <br/><TextGenerate text="It still feels like localhost, your agents’ home away from 127.0.0.1" delay={850} step={22}/></p>
        <div className="hero-actions hero-enter hero-delay-2">
          <Start/>
          <a className="button secondary" href={repo}><Github size={18}/>GitHub</a>
        </div>
      </section>
      <a className="year-banner" href="/year/"><span className="year-banner-gift" aria-hidden>🎁</span>See Your Year with Agents 2026 <ArrowRight size={14}/></a>

      <div className="demo-wrap hero-enter hero-delay-5"><Demo/></div>

      <section className="landing-benefits landing-pillar" id="feels-local" aria-labelledby="feels-local-title">
        <div className="landing-section-heading" data-reveal><h2 id="feels-local-title">Feels local.<br/><span>Keep your tools, files, and workflow.</span></h2></div>
        <article className="benefit-row benefit-row-tools" data-reveal>
          <div className="benefit-copy">
            <h3>Keep your favorite tools.</h3>
            <p className="terminal-tools">Keep your terminal <span className="terminal-tool"><img src="/icons/tmux.svg" width="18" height="18" alt=""/>tmux</span> <span className="terminal-tool"><img src="/icons/cmux.png" width="20" height="20" alt=""/>cmux</span> <span className="terminal-tool"><img src="/icons/herdr.png" width="20" height="20" alt=""/>Herdr</span> <span className="terminal-tool"><img src="/icons/rex.png" width="20" height="20" alt=""/>Rex</span> and your editor.</p>
          </div>
          <div className="supported-agents-grid" aria-label="Supported agents">
            <ul>{agents.map((a, i) => <li key={a.cmd} style={{ '--i': i } as CSSProperties}><img src={'/icons/' + a.icon} width="20" height="20" alt=""/>{a.name}</li>)}</ul>
          </div>
        </article>
        <article className="benefit-row" data-reveal>
          <div className="benefit-copy"><h3>Your Mac, on your terms.</h3><p>Your agents run in the cloud, but they reach the files and tools on your Mac only as far as you allow: Ask for approval, Approve for me, or Full access.</p></div>
          <PermissionShowcase/>
        </article>
      </section>

      <section className="landing-benefits landing-pillar" id="one-place" aria-labelledby="one-place-title">
        <div className="landing-section-heading" data-reveal><h2 id="one-place-title">One place.<br/><span>Every machine and session together.</span></h2></div>
        <article className="benefit-row" data-reveal>
          <div className="benefit-copy"><h3>Idle machines become agent computers.</h3><p>Add a spare MacBook, a Mac mini, or any other spare machine as a worker computer. The cloud computer sends builds and heavy jobs to whichever one is free, including iOS and macOS builds that need a Mac.</p></div>
          <WorkerShowcase/>
        </article>
        <article className="benefit-row benefit-row-mobile" id="mobile" data-reveal>
          <div className="benefit-copy mobile-copy">
            <h3 id="mobile-title">Your sessions. Wherever you are.</h3>
            <p>Check on your cloud agents from your iPhone and keep them moving.</p>
            <ul className="mobile-features">
              <li><Check size={16}/><strong>Every session at a glance</strong></li>
              <li><Check size={16}/><strong>Follow replies and commands</strong></li>
              <li><Check size={16}/><strong>Reply, stop, or start</strong></li>
            </ul>
            <div className="mobile-actions"><a className="button primary" href={appStore}><Smartphone size={17}/>Download on the App Store<ArrowUpRight size={16}/></a></div>
          </div>
          <figure className="mobile-stage" aria-label="Fennec for iPhone"><MobileShowcase/></figure>
        </article>
      </section>

      <section className="landing-benefits landing-pillar" id="always-on" aria-labelledby="always-on-title">
        <div className="landing-section-heading" data-reveal><h2 id="always-on-title">Always on.<br/><span>A home that never sleeps.</span></h2></div>
        <article className="benefit-row" data-reveal>
          <div className="benefit-copy"><h3>Cloud computer, 24/7.</h3><p>Close your laptop and the session is still there. The cloud computer keeps the work going and scales up or down with your workload.</p></div>
          <WorkflowArchitecture/>
        </article>
        <article className="benefit-row" data-reveal>
          <div className="benefit-copy"><h3>Same session. Same context.</h3><p>Close your laptop or detach anytime; the session keeps running in the cloud. Run <code>fen</code> to jump right back in.</p></div>
          <figure className="benefit-proof resume-proof"><code><span>›</span> fen<i className="terminal-cursor" aria-hidden="true"/></code><div className="resume-session"><img src="/icons/codex-color.svg" width="22" height="22" alt=""/><div><strong>Fix duplicate webhook deliveries</strong><span>Codex · maple-river</span></div><ArrowRight size={16}/></div></figure>
        </article>
      </section>

      <section className="landing-setup" id="get-started" aria-labelledby="setup-title" data-reveal>
        <div className="landing-section-heading"><h2 id="setup-title">From your Mac<br/><span>to your first cloud session.</span></h2></div>
        <div className="setup-grid">
          <ol className="setup-steps">
            <li><span>1</span><div><h3>Download and sign in.</h3><p>Install on Apple Silicon and sign in with Runta.</p></div></li>
            <li><span>2</span><div><h3>Choose your agent.</h3><p>Select Cloud computer with your existing model account.</p></div></li>
            <li><span>3</span><div><h3>Start from your terminal.</h3><p>Run <code>codex</code>, <code>claude</code>, or <code>agy</code> as usual.</p></div></li>
          </ol>
          <div className="setup-costs"><h3>What you pay for.</h3><dl><div><dt>Fennec</dt><dd>Free and <a href={repo}>open source</a>.</dd></div><div><dt>Cloud</dt><dd>Runta pricing, or <a href="/self-hosted/">self-hosted</a>.</dd></div><div><dt>Model</dt><dd>Bring your own.</dd></div></dl><a className="text-link" href="/pricing/">See plans and pricing <ArrowUpRight size={15}/></a></div>
        </div>
        <div className="setup-actions"><Start/><a className="text-link" href={repo + '#get-started'}>Setup guide <ArrowUpRight size={15}/></a></div>
      </section>

      {showComparison && <section className="landing-compare" id="compare" aria-labelledby="compare-title" data-reveal>
        <div className="landing-section-heading"><h2 id="compare-title">All your computers, working for you.<br/><span>How Fennec compares.</span></h2></div>
        <Comparison/>
      </section>}

      {showRouting && <section className="landing-routing" id="model-routing" aria-labelledby="routing-title" data-reveal>
        <div className="landing-section-heading"><h2 id="routing-title">Any agent. Any provider.<br/><span>Optional LLM gateway routing.</span></h2></div>
        <MagpieArchitecture/>
      </section>}

      <aside className="computer-use-aside" data-reveal><div><strong>Every layer can be yours.</strong><p>Run Fennec on Runta Cloud or on a Linux server you host. Fully self-hosted needs no Runta account.</p></div><a className="text-link" href="/self-hosted/">Explore Self-hosted <ArrowUpRight size={15}/></a></aside>

      <section className="faq-section" id="faq" data-reveal><h2>A few things to know.</h2><div>{([
        ['Which agents does it support?', 'Cloud execution is available for ' + agents.map(a => a.name).join(', ') + '. Cursor CLI uses cursor-agent; your Cursor editor command stays unchanged.'],
        ['Can I use my existing model account?', 'Yes. Fennec synchronizes supported native agent credentials into isolated cloud configuration. The built-in LLM gateway is optional for model routing and selection. Cursor CLI uses its native account. For OpenCode 2 accounts, use the built-in gateway: credentials stored only in its database are not yet synchronized.'],
        ['Where does the work actually run?', 'The agent loop (model calls and orchestration) runs on the cloud computer, or on a self-hosted Linux server. Most of the workload, including commands, builds, and file reads and writes, runs on your own machines: your Mac and any connected worker computers.'],
        ['What happens when I close my Mac?', 'The cloud session keeps running while its cloud computer is available. Work that already has its files and dependencies in the cloud can continue. Steps that need your Mac wait until it reconnects.'],
        ['Are my files automatically mirrored?', 'No. Your starting directory provides context; it is not permission to copy your entire home folder. The agent selects task-relevant files, works in a cloud checkout, and reconciles changes back to your Mac.'],
        ['Can I bring an existing conversation?', 'Yes, using your agent’s supported resume command. Fennec brings the local conversation history into the cloud session so you can continue there.'],
        ['Can I keep my terminal tools and shortcuts?', 'Yes. Keep tmux, cmux, Herdr, Rex, and your terminal workflow. Fennec supports clipboard image paste in supported cloud agent terminals, input prediction for supported terminal input, and approved cmux hooks for cloud Codex sessions.'],
        ['Does Fennec support self-hosting?', 'Yes. A self-hosted deployment runs on a Linux server with Docker instead of a Runta cloud computer, with no Runta account. Your Mac connects to it directly over SSH. See the Self-hosted page for setup instructions.'],
        ['Are cloud and model usage included?', 'No. Cloud compute is billed through your Runta account, and model usage depends on your provider’s plan or usage billing. They are separate from the macOS companion.'],
        ['What part of Fennec is open source?', <>The Mac app, the iPhone app, and the self-hosting image, all at <a href={repo}>github.com/runta-dev/fennec</a>. The Runta Cloud infrastructure is proprietary.</>],
        ['How can I contribute to Fennec?', <>Open a pull request on <a href={repo}>github.com/runta-dev/fennec</a> and follow <a href={repo + '/blob/main/DEVELOP.md'}>DEVELOP.md</a>.</>],
        ['What license does Fennec use?', 'The Apache License 2.0, so you can use Fennec commercially. Keep the Fennec and Runta branding.'],
      ] as [string, ReactNode][]).map(([q, a]) => <details key={q}><summary>{q}<span className="faq-plus" aria-hidden="true">+</span></summary><p>{a}</p></details>)}</div></section>

      <section className="final-cta" data-reveal><img className="final-cta-fox" src="/fennec.svg" width="72" height="72" alt="Fennec"/><h2>Give your agents an always-on home.</h2><p>Close your laptop. Your sessions keep going.</p><Start/></section>
    </main>
    <SiteFooter/>
  </>;
}
