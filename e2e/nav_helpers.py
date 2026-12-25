"""Shared Playwright helpers for the single-row header & AppMenu dropdown."""

from playwright.sync_api import Locator, Page, expect


def open_app_menu(page: Page) -> Locator:
    """Open the hamburger menu if it is not already open and return its panel locator."""
    trigger = page.get_by_role("button", name="Open menu")
    panel = page.locator("#app-menu-panel")
    if trigger.get_attribute("aria-expanded") != "true":
        trigger.click()
    expect(panel).to_be_visible()
    return panel


def close_app_menu(page: Page) -> None:
    """Close the hamburger menu if it is currently open."""
    trigger = page.get_by_role("button", name="Open menu")
    if trigger.get_attribute("aria-expanded") == "true":
        page.keyboard.press("Escape")
    expect(page.locator("#app-menu-panel")).to_be_hidden()


def select_group(page: Page, name: str, *, exact: bool = False) -> None:
    """Open the app menu and select a group by visible name."""
    panel = open_app_menu(page)
    panel.get_by_role("group", name="Groups").get_by_role("button", name=name, exact=exact).click()
    expect(panel).to_be_hidden()


def switch_demo_user(page: Page, name: str, *, exact: bool = False) -> None:
    """Open the app menu and switch demo user via the dev-only switcher."""
    panel = open_app_menu(page)
    panel.get_by_role("group", name="Switch demo user").get_by_role(
        "button", name=name, exact=exact
    ).click()
    expect(panel).to_be_hidden()


def open_profile(page: Page, name: str | None = None) -> Locator:
    """Open the app menu and click the Profile & avatar button to open the dialog."""
    panel = open_app_menu(page)
    if name:
        panel.locator(".app-menu-profile-btn", has_text=name).click()
    else:
        panel.locator(".app-menu-profile-btn").click()
    expect(panel).to_be_hidden()
    dialog = page.locator("dialog[open]")
    expect(dialog).to_be_visible()
    return dialog


def open_new_group(page: Page) -> Locator:
    """Open the app menu and click + New Group."""
    panel = open_app_menu(page)
    panel.get_by_role("button", name="+ New Group").click()
    expect(panel).to_be_hidden()
    dialog = page.locator("dialog[open]")
    expect(dialog).to_be_visible()
    return dialog
