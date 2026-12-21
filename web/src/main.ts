import './styles.css';
import { RouteLLMApp } from './app.ts';

const root = document.getElementById('app');
if (root) {
  const app = new RouteLLMApp(root);
  void app.start();
}
