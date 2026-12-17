#!/bin/bash
# View a Jira issue with AI Analysis support
# Usage: view-issue.sh <ISSUE-KEY> [--comments N]

ISSUE_KEY="$1"
shift
EXTRA_ARGS="$@"

# Function to extract plain text from Atlassian Document Format (ADF)
extract_adf_text() {
    jq -r '
    def extract_text:
        if type == "object" then
            if .type == "text" then
                .text // ""
            elif .type == "hardBreak" then
                "\n"
            elif .type == "rule" then
                "\n---\n"
            elif .type == "heading" then
                "\n" + (if .attrs.level == 1 then "# "
                       elif .attrs.level == 2 then "## "
                       elif .attrs.level == 3 then "### "
                       elif .attrs.level == 4 then "#### "
                       else "##### " end) + (.content // [] | map(extract_text) | join("")) + "\n"
            elif .type == "paragraph" then
                (.content // [] | map(extract_text) | join("")) + "\n"
            elif .type == "bulletList" then
                (.content // [] | map(extract_text) | join(""))
            elif .type == "orderedList" then
                (.content // [] | map(extract_text) | join(""))
            elif .type == "listItem" then
                "  • " + (.content // [] | map(extract_text) | join("")) + "\n"
            elif .type == "codeBlock" then
                "\n```\n" + (.content // [] | map(extract_text) | join("")) + "```\n"
            elif .type == "blockquote" then
                "> " + (.content // [] | map(extract_text) | join(""))
            else
                (.content // [] | map(extract_text) | join(""))
            end
        elif type == "array" then
            map(extract_text) | join("")
        else
            ""
        end;
    extract_text
    ' 2>/dev/null
}

RAW_DATA=$(jira issue view "$ISSUE_KEY" --raw 2>/dev/null)

# Client / Region / Environment, as in the Jira web UI's right pane. Each is
# a multi-select field; fields the ticket doesn't have are left out.
ENV_LINE=$(echo "$RAW_DATA" | jq -r '
    def vals(f): (f // []) | map(.value) | join(", ");
    [
        ["🏢 Client", vals(.fields.customfield_10403)],
        ["🌍 Region", vals(.fields.customfield_10404)],
        ["🖥️  Environment", vals(.fields.customfield_10405)]
    ]
    | map(select(.[1] != "") | "\(.[0]): \(.[1])")
    | join("   ")
' 2>/dev/null)

# Show the standard jira view first (without comments initially), with the
# Client/Region/Environment row added just above the Description
if [[ -n "$ENV_LINE" ]]; then
    jira issue view "$ISSUE_KEY" --plain | ENV_LINE="  $ENV_LINE" awk '
        !done && /-- Description --/ { print ENVIRON["ENV_LINE"]; print ""; done = 1 }
        { print }
        END { if (!done) { print ""; print ENVIRON["ENV_LINE"] } }
    '
else
    jira issue view "$ISSUE_KEY" --plain
fi

# The AI Analysis field (available on both EST and EP tickets)
AI_ANALYSIS=$(echo "$RAW_DATA" | jq -r '.fields.customfield_11723 // empty')

if [[ -n "$AI_ANALYSIS" && "$AI_ANALYSIS" != "null" ]]; then
    echo ""
    echo -e "\033[1;36m━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\033[0m"
    echo -e "\033[1;33m📊 AI Analysis\033[0m"
    echo -e "\033[1;36m━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\033[0m"
    echo ""
    echo "$AI_ANALYSIS" | extract_adf_text
    echo ""
fi

# Display subtasks
SUBTASKS=$(echo "$RAW_DATA" | jq -r '.fields.subtasks // []')
SUBTASK_COUNT=$(echo "$SUBTASKS" | jq 'length')

if [[ "$SUBTASK_COUNT" -gt 0 ]]; then
    echo ""
    echo -e "\033[1;36m━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\033[0m"
    echo -e "\033[1;33m📋 Sub-issues ($SUBTASK_COUNT)\033[0m"
    echo -e "\033[1;36m━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\033[0m"
    echo ""
    echo "$SUBTASKS" | jq -r '.[] | "  \(if .fields.issuetype.name == "Sub-bug" then "🪲" else "☑" end)  \(.key)  [\(.fields.status.name)]  \(.fields.summary)"'
    echo ""
fi

# Now show comments
echo -e "\033[1;36m━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\033[0m"
echo -e "\033[1;33m💬 Comments\033[0m"
echo -e "\033[1;36m━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\033[0m"
jira issue view "$ISSUE_KEY" --comments 50 --plain 2>/dev/null | sed -n '/^[0-9]* Comment/,$p'
