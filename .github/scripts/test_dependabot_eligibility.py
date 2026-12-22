import ast
from pathlib import Path
import re
import unittest


WORKFLOW = Path(__file__).resolve().parents[1] / "workflows" / "auto-merge.yml"
CONTEXT = {
    "github.event.pull_request.user.login": "author",
    "needs.fetch-metadata.outputs.package-ecosystem": "ecosystem",
    "needs.fetch-metadata.outputs.update-type": "update_type",
}
ALLOWED_NODES = (
    ast.Expression,
    ast.BoolOp,
    ast.And,
    ast.Or,
    ast.Compare,
    ast.Eq,
    ast.Constant,
    ast.Name,
    ast.Load,
)


def job_condition(workflow_path, job_name):
    lines = workflow_path.read_text(encoding="utf-8").splitlines()
    start = lines.index(f"  {job_name}:") + 1
    section = []
    for line in lines[start:]:
        if line.startswith("  ") and not line.startswith("    "):
            break
        section.append(line)
    condition_line = next((index for index, line in enumerate(section) if line.startswith("    if:")), None)
    if condition_line is None:
        raise AssertionError(f"Missing job condition for {job_name}")
    value = section[condition_line].split("if:", 1)[1].strip()
    if value == ">-":
        expression_lines = []
        for line in section[condition_line + 1:]:
            if not line.startswith("      "):
                break
            expression_lines.append(line.strip())
        value = " ".join(expression_lines)
    match = re.fullmatch(r"\$\{\{\s*(.*?)\s*\}\}", value)
    if not match:
        raise AssertionError(f"Invalid job condition for {job_name}")
    return match.group(1)


def evaluate_condition(expression, **context):
    for github_context, test_name in sorted(CONTEXT.items(), key=lambda item: -len(item[0])):
        expression = expression.replace(github_context, test_name)
    expression = expression.replace("&&", " and ").replace("||", " or ")
    tree = ast.parse(expression, mode="eval")
    if any(not isinstance(node, ALLOWED_NODES) for node in ast.walk(tree)):
        raise AssertionError("Unexpected syntax in workflow condition")
    return eval(compile(tree, "<workflow-condition>", "eval"), {"__builtins__": {}}, context)


class DependabotEligibilityTest(unittest.TestCase):
    def test_workflow_uses_pull_request_target(self):
        source = WORKFLOW.read_text(encoding="utf-8")
        self.assertIn("  pull_request_target:\n", source)
        self.assertNotIn("  pull_request:\n", source)

    def test_metadata_fetch_uses_pull_request_author(self):
        condition = job_condition(WORKFLOW, "fetch-metadata")
        for author, expected in (("dependabot[bot]", True), ("maintainer", False)):
            with self.subTest(author=author):
                self.assertEqual(evaluate_condition(condition, author=author), expected)

    def test_auto_merge_accepts_only_dependabot_action_patch_and_minor_updates(self):
        condition = job_condition(WORKFLOW, "auto-merge")
        cases = (
            ("dependabot[bot]", "github_actions", "version-update:semver-patch", True),
            ("dependabot[bot]", "github_actions", "version-update:semver-minor", True),
            ("dependabot[bot]", "github_actions", "version-update:semver-major", False),
            ("dependabot[bot]", "github_actions", "security-update", False),
            ("dependabot[bot]", "gomod", "version-update:semver-patch", False),
            ("someone-else", "github_actions", "version-update:semver-patch", False),
        )
        for author, ecosystem, update_type, expected in cases:
            with self.subTest(author=author, ecosystem=ecosystem, update_type=update_type):
                self.assertEqual(
                    evaluate_condition(
                        condition,
                        author=author,
                        ecosystem=ecosystem,
                        update_type=update_type,
                    ),
                    expected,
                )


if __name__ == "__main__":
    unittest.main()
