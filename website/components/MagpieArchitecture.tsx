import { Network, Puzzle, Route } from 'lucide-react';
import './magpie-architecture.css';

const leftPaths = [
  "M0 24 C 38 24, 38 144, 76 144",
  "M0 84 C 38 84, 38 144, 76 144",
  "M0 144 L 76 144",
  "M0 204 C 38 204, 38 144, 76 144",
  "M0 264 C 38 264, 38 144, 76 144",
];

const rightPaths = [
  "M0 144 C 38 144, 38 42, 76 42",
  "M0 144 L 76 144",
  "M0 144 C 38 144, 38 246, 76 246",
];

export default function MagpieArchitecture() {
  return (
    <figure className="magpie-architecture" aria-label="Optional model routing with the built-in LLM gateway, a component of Fennec, connecting your agents to your providers">
      <div className="magpie-grid">
        <div className="magpie-col magpie-col-agents">
          <div className="magpie-col-label">YOUR AGENTS</div>
          <div className="magpie-agents-stack">
            <div className="magpie-agent-card"><img src="/icons/claudecode-color.svg" width="18" height="18" alt=""/><strong>Claude Code</strong><i className="magpie-dot magpie-dot-right" style={{ animationDelay: '0s' }} aria-hidden="true"/></div>
            <div className="magpie-agent-card"><img src="/icons/codex-color.svg" width="18" height="18" alt=""/><strong>Codex</strong><i className="magpie-dot magpie-dot-right" style={{ animationDelay: '0.65s' }} aria-hidden="true"/></div>
            <div className="magpie-agent-card"><img src="/icons/antigravity.svg" width="18" height="18" alt=""/><strong>Antigravity</strong><i className="magpie-dot magpie-dot-right" style={{ animationDelay: '1.3s' }} aria-hidden="true"/></div>
            <div className="magpie-agent-card"><img src="/icons/opencode.svg" width="18" height="18" alt=""/><strong>OpenCode</strong><i className="magpie-dot magpie-dot-right" style={{ animationDelay: '1.95s' }} aria-hidden="true"/></div>
            <div className="magpie-agent-card magpie-agent-more">
              <span>+ 5 more</span>
              <div className="magpie-more-icons" aria-hidden="true">
                <img src="/icons/cursor.svg" width="14" height="14" alt=""/>
                <img src="/icons/pi.svg" width="14" height="14" alt=""/>
                <img src="/icons/kimi-color.svg" width="14" height="14" alt=""/>
                <img src="/icons/xai.svg" width="14" height="14" alt=""/>
              </div>
              <i className="magpie-dot magpie-dot-right" style={{ animationDelay: '2.6s' }} aria-hidden="true"/>
            </div>
          </div>
        </div>

        <div className="magpie-wires" aria-hidden="true">
          <svg viewBox="0 0 76 288" preserveAspectRatio="none">
            {leftPaths.map((d, i) => <path key={"base-l-" + i} className="magpie-wire-base" d={d}/>)}
            {leftPaths.map((d, i) => (
              <path
                key={"beam-l-" + i}
                className="magpie-wire-beam"
                d={d}
                pathLength={100}
                style={{ animationDelay: `${i * 0.65}s` }}
              />
            ))}
          </svg>
        </div>

        <div className="magpie-hub-col">
          {/* Magpie ships inside Fennec: the dashed boundary is Fennec, the hub its routing component. */}
          <div className="magpie-fennec">
            <span className="magpie-fennec-legend"><img src="/fennec.svg" width="16" height="16" alt=""/>Fennec</span>
            <div className="magpie-hub">
              <div className="magpie-hub-brand"><img className="magpie-bird" src="/icons/magpie.svg" width="22" height="22" alt=""/><strong>LLM Gateway</strong></div>
              <ul className="magpie-components" aria-label="Gateway components">
                <li><Network aria-hidden="true"/>Gateway</li>
                <li><Route aria-hidden="true"/>Routing</li>
                <li><Puzzle aria-hidden="true"/>Plugins</li>
              </ul>
            </div>
          </div>
        </div>

        <div className="magpie-wires" aria-hidden="true">
          <svg viewBox="0 0 76 288" preserveAspectRatio="none">
            {rightPaths.map((d, i) => <path key={"base-r-" + i} className="magpie-wire-base" d={d}/>)}
            {rightPaths.map((d, i) => (
              <path
                key={"beam-r-" + i}
                className="magpie-wire-beam magpie-wire-beam-out"
                d={d}
                pathLength={100}
                style={{ animationDelay: `${0.55 + i * 0.95}s` }}
              />
            ))}
          </svg>
        </div>

        <div className="magpie-col magpie-col-providers">
          <div className="magpie-col-label">YOUR PROVIDERS</div>
          <div className="magpie-providers-stack">
            <div className="magpie-provider-card">
              <i className="magpie-dot magpie-dot-left" style={{ animationDelay: '1.15s' }} aria-hidden="true"/>
              <strong>API keys</strong>
              <ul className="magpie-provider-list">
                <li><img src="/icons/deepseek-color.svg" width="16" height="16" alt=""/>DeepSeek</li>
                <li><img src="/icons/kimi-color.svg" width="15" height="15" alt=""/>Kimi</li>
                <li><img src="/icons/zai.svg" width="15" height="15" alt=""/>Z.ai</li>
                <li><img src="/icons/openrouter.svg" width="15" height="15" alt=""/>OpenRouter</li>
              </ul>
            </div>
            <div className="magpie-provider-card">
              <i className="magpie-dot magpie-dot-left" style={{ animationDelay: '2.1s' }} aria-hidden="true"/>
              <strong>Subscriptions</strong>
              <ul className="magpie-provider-list">
                <li><img src="/icons/claude-color.svg" width="15" height="15" alt=""/>Claude</li>
                <li><img src="/icons/gemini-color.svg" width="15" height="15" alt=""/>Gemini</li>
                <li><img src="/icons/chatgpt.svg" width="15" height="15" alt=""/>ChatGPT</li>
                <li><img src="/icons/copilot.svg" width="15" height="15" alt=""/>Copilot</li>
              </ul>
            </div>
            <div className="magpie-provider-card">
              <i className="magpie-dot magpie-dot-left" style={{ animationDelay: '3.05s' }} aria-hidden="true"/>
              <strong>Local models</strong>
              <ul className="magpie-provider-list">
                <li><img src="/icons/ollama.svg" width="15" height="15" alt=""/>Ollama</li>
                <li><img src="/icons/lmstudio.svg" width="15" height="15" alt=""/>LM Studio</li>
              </ul>
            </div>
          </div>
        </div>
      </div>
    </figure>
  );
}
