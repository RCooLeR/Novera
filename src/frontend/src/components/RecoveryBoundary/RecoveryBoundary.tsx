import { Component, type ReactNode } from "react";
import { recordRendererDiagnostic, rendererDiagnosticLocation } from "../../app/rendererDiagnostics";
import { RefreshCw } from "lucide-react";

interface Props {
  children: ReactNode;
  label: string;
  resetKey?: number;
}

interface State {
  failed: boolean;
}

// Keep the store and its native event subscriptions alive while a failed
// pane is replaced. A healthy pane must not remount on every tab switch.
export default class RecoveryBoundary extends Component<Props, State> {
  state: State = { failed: false };

  static getDerivedStateFromError(): State {
    return { failed: true };
  }

  componentDidCatch() {
    recordRendererDiagnostic("NVR-RENDER");
  }

  componentDidUpdate(previous: Props, previousState: State) {
    if (previousState.failed && previous.resetKey !== this.props.resetKey) {
      this.setState({ failed: false });
    }
  }

  render() {
    if (!this.state.failed) return this.props.children;
    return (
      <div className="recovery" role="alert">
        <strong>Couldn’t display the {this.props.label}.</strong>
        <span>Error code: NVR-RENDER. {rendererDiagnosticLocation}</span>
        <button className="btn" onClick={() => this.setState({ failed: false })}>
          <RefreshCw size={14} aria-hidden="true" /> Try again
        </button>
      </div>
    );
  }
}
