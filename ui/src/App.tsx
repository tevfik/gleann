import { useEffect, useState } from 'react';
import { Routes, Route, Link, useLocation } from 'react-router-dom';
import { Database, Brain, GitMerge, Sparkles, MessageSquare, Settings, Share2, Sun, Moon, AlertCircle } from 'lucide-react';

import { Chat } from './components/Chat';
import { Memory } from './components/Memory';
import { KnowledgeGraph } from './components/KnowledgeGraph';
import { Indexes } from './components/Indexes';
import { Graph } from './components/Graph';
import { System } from './components/System';
import { isLightTheme, setLightTheme } from './theme';

function App() {
  const location = useLocation();
  const isChat = location.pathname === '/';
  const [light, setLight] = useState(isLightTheme);
  useEffect(() => setLightTheme(light), [light]);

  // Without a token every request fails, and pages with nothing in them would
  // look like an empty server.
  const [authRequired, setAuthRequired] = useState(false);
  useEffect(() => {
    fetch('/api/tasks').then(res => setAuthRequired(res.status === 401)).catch(() => {});
  }, []);

  const getNavClass = (path: string) => {
    const isActive = location.pathname === path;
    return `flex items-center gap-2 px-2.5 sm:px-3 py-1.5 rounded-lg text-sm font-medium transition-all ${
      isActive ? 'text-white bg-white/10' : 'text-gray-400 hover:text-white hover:bg-white/5'
    }`;
  };

  return (
    <div className="h-screen bg-[#0b0c10] text-gray-200 font-sans selection:bg-blue-500/30 flex flex-col overflow-hidden">
      <div className="fixed top-0 left-1/2 -translate-x-1/2 w-[min(1000px,100vw)] h-[600px] bg-blue-900/10 rounded-full blur-[120px] pointer-events-none z-0" />

      <nav className="relative z-20 flex items-center justify-between px-3 md:px-6 py-3 border-b border-white/5 bg-black/40 backdrop-blur-xl h-[65px] flex-shrink-0">
        <div className="flex items-center gap-3">
          <div className="w-8 h-8 rounded-lg bg-gradient-to-br from-blue-600 to-blue-500 flex items-center justify-center shadow-[0_0_15px_rgba(168,85,247,0.3)]">
            <Sparkles className="w-4 h-4 text-white" />
          </div>
          <span className="hidden sm:inline font-bold text-lg tracking-wide text-white">Gleann</span>
        </div>
        <div className="flex gap-0.5 sm:gap-1 md:gap-2">
          <Link to="/" title="Ask/Chat" className={getNavClass('/')}>
            <MessageSquare className="w-4 h-4" /> <span className="sr-only lg:not-sr-only">Ask/Chat</span>
          </Link>
          <Link to="/memory" title="Memory" className={getNavClass('/memory')}>
            <Brain className="w-4 h-4" /> <span className="sr-only lg:not-sr-only">Memory</span>
          </Link>
          <Link to="/knowledge" title="Knowledge Graph" className={getNavClass('/knowledge')}>
            <Share2 className="w-4 h-4" /> <span className="sr-only lg:not-sr-only">Knowledge Graph</span>
          </Link>
          <Link to="/indexes" title="Indexes" className={getNavClass('/indexes')}>
            <Database className="w-4 h-4" /> <span className="sr-only lg:not-sr-only">Indexes</span>
          </Link>
          <Link to="/graph" title="AST Graph" className={getNavClass('/graph')}>
            <GitMerge className="w-4 h-4" /> <span className="sr-only lg:not-sr-only">AST Graph</span>
          </Link>
          <Link to="/system" title="System" className={getNavClass('/system')}>
            <Settings className="w-4 h-4" /> <span className="sr-only lg:not-sr-only">System</span>
          </Link>
          <button onClick={() => setLight(!light)} title={light ? 'Dark mode' : 'Light mode'} aria-label={light ? 'Dark mode' : 'Light mode'}
            className="px-2.5 py-1.5 rounded-lg text-gray-400 hover:text-white hover:bg-white/5 transition-all">
            {light ? <Moon className="w-4 h-4" /> : <Sun className="w-4 h-4" />}
          </button>
        </div>
      </nav>

      <div className={`flex-1 relative z-10 ${isChat ? 'overflow-hidden' : 'overflow-y-auto'}`}>
        {authRequired ? <TokenNeeded /> : <Routes>
          <Route path="/" element={<Chat />} />
          <Route path="/memory" element={<Memory />} />
          <Route path="/knowledge" element={<KnowledgeGraph />} />
          <Route path="/indexes" element={<Indexes />} />
          <Route path="/graph" element={<Graph />} />
          <Route path="/system" element={<System />} />
        </Routes>}
      </div>
    </div>
  );
}

function TokenNeeded() {
  const code = 'bg-black/30 px-1 py-0.5 rounded text-amber-100';
  return (
    <div className="flex justify-center px-4 pt-24">
      <div role="alert" className="flex items-start gap-3 bg-amber-500/10 border border-amber-500/20 p-4 rounded-xl text-amber-200 max-w-md">
        <AlertCircle className="w-5 h-5 flex-shrink-0 mt-0.5" />
        <div className="text-sm">
          <strong className="font-semibold block mb-1">Authentication required</strong>
          Open this page with <code className={code}>?token=&lt;token&gt;</code> (run <code className={code}>gleann token show</code> in your terminal).
        </div>
      </div>
    </div>
  );
}

export default App;
