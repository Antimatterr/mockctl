import { render } from 'solid-js/web';
import { App } from './components/App';
import { preloadEditor } from './components/CodeEditor';
import { start } from './store';
import './styles.css';

render(() => <App />, document.getElementById('app')!);
start();
// The body editor is a separate chunk: fetch it once the page is up, so it is ready before it's needed.
(window.requestIdleCallback ?? ((f: () => void) => setTimeout(f, 300)))(() => void preloadEditor().catch(() => {}));
