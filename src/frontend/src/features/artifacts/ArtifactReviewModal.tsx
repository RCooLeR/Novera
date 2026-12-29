import ConfirmModal from "../../components/ConfirmModal";
import { useStore } from "../../state/store";

export default function ArtifactReviewModal() {
  const review = useStore((state) => state.artifactReview);
  const confirm = useStore((state) => state.confirmArtifact);
  if (!review) return null;
  return (
    <ConfirmModal
      title="Register this file as an artifact?"
      body={
        <>
          Novera will record <bdi>{review.path}</bdi> in <code>.novera/artifacts.json</code> in this workspace.
          The registry may appear in source control. The file itself stays in place.
        </>
      }
      confirmLabel="Register file"
      onConfirm={() => void confirm()}
      onCancel={() => useStore.setState({ artifactReview: null })}
    />
  );
}
