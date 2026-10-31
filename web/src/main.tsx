import { render } from 'solid-js/web';
import { App } from './components/App';
import { start } from './store';
import './styles.css';

render(() => <App />, document.getElementById('app')!);
start();
